#!/usr/bin/env bash
# Extract Overture Maps buildings into gzip NDJSON files, one per 1 degree
# cell, for the ntmaps-buildings command to bake into 3D Tiles.
#
#   scripts/overture-extract.sh -release 2026-11-18.0 \
#       -bounds -74.30,40.45,-73.45,41.15 -out extract/
#
# Needs the DuckDB CLI, version 1.3 or newer, on PATH (https://duckdb.org) and
# network access to the public Overture bucket (s3://overturemaps-us-west-2, no
# credentials). Each 1 degree cell is a few minutes of remote Parquet reads and
# a lot of bandwidth, far more than one city needs, so mind a metered link.
#
# Each cell is written to <out>/<release>/c_<lon>_<lat>.ndjson.gz, where <lon>
# and <lat> are the signed integer floor of the cell's west and south edges
# (longitude -73.5 is in c_-74_...). Each release has its own directory, so a
# later release never finds, skips and keeps an earlier release's files;
# ntmaps-buildings takes the same <out> as -extract and reads <out>/<release>.
# A file holds one JSON row per building and building part whose bounding-box
# centre lies in the cell, [lon, lon+1) by [lat, lat+1), whatever -bounds
# says: the bounds only choose which cells are extracted. A cell with no
# buildings is an empty file, which ntmaps-buildings reads as an empty cell.
# Cells whose file already exists are skipped, so a run can be resumed. A
# cell is written to <file>.tmp and renamed when DuckDB succeeds; a
# failed cell leaves no file, the other cells are still tried, and the exit
# status is 1. Features whose bbox crosses the antimeridian, or is centred
# exactly at lon 180 or lat 90, are not extracted (no cell holds them).
#
# Row keys: id, type (building or building_part), building_id (null for a
# building), height, min_height, num_floors, is_underground, has_parts,
# subtype, class, name (the primary one), sources (distinct dataset names),
# outline_source (the dataset of the feature itself), height_source (the
# dataset its height is from, when it is another), geometry (GeoJSON).
# building_part has no has_parts, subtype or class column: they are null.
#
# Environment:
#   OVERTURE_BASE  Parquet root holding type=building/ and type=building_part/
#                  (default s3://overturemaps-us-west-2/release/<release>/theme=buildings).
#                  A local directory works, which is how this script is tested.
#
# Run "overture-extract.sh --self-test" to check the argument and cell
# arithmetic without DuckDB or a network.

set -euo pipefail

PROG=${0##*/}

usage() {
	cat <<EOF
usage: $PROG -release <release> -bounds west,south,east,north -out <dir>
       $PROG --self-test

Extract Overture buildings and building parts for every 1 degree cell that
overlaps the bounds into <dir>/<release>/c_<lon>_<lat>.ndjson.gz (signed
integer floor of the cell's west and south edges), skipping cells whose file
already exists.

  -release <release>   Overture release, for example 2026-11-18.0
  -bounds w,s,e,n      longitude/latitude box in degrees, west < east and
                       south < north, within +-180 and +-90 (a leading minus
                       is fine: -bounds -74.30,40.45,-73.45,41.15)
  -out <dir>           output directory; the files go in <dir>/<release>,
                       created if needed (ntmaps-buildings -extract <dir>)
  --self-test          check the cell arithmetic and argument checks, then exit

Needs the duckdb CLI on PATH. Set OVERTURE_BASE to read a different Parquet
root than s3://overturemaps-us-west-2/release/<release>/theme=buildings.
EOF
}

# die prints a message and the usage text, and exits 2.
die() {
	echo "$PROG: $*" >&2
	usage >&2
	exit 2
}

# is_number succeeds for an optionally signed decimal such as -74.30, 5, .5.
is_number() {
	[[ $1 =~ ^[-+]?([0-9]+\.?[0-9]*|\.[0-9]+)$ ]]
}

# floor_int prints the floor of a decimal as an integer. awk's int()
# truncates toward zero, so a negative non-integer is stepped down one.
floor_int() {
	awk -v x="$1" 'BEGIN { f = int(x); if (f > x) f--; printf "%d\n", f }'
}

# ceil_int prints the ceiling of a decimal as an integer.
ceil_int() {
	awk -v x="$1" 'BEGIN { c = int(x); if (c < x) c++; printf "%d\n", c }'
}

# num_lt succeeds when decimal $1 is less than decimal $2.
num_lt() {
	awk -v a="$1" -v b="$2" 'BEGIN { exit !(a + 0 < b + 0) }'
}

# num_within succeeds when decimal $1 lies in [-$2, $2].
num_within() {
	awk -v a="$1" -v m="$2" 'BEGIN { exit !(a + 0 >= -m && a + 0 <= m) }'
}

# parse_bounds checks "west,south,east,north" and sets WEST, SOUTH, EAST and
# NORTH. It returns 1 with a message in BOUNDS_ERR if the bounds are bad.
parse_bounds() {
	local IFS=, parts commas=${1//[^,]/}
	read -r -a parts <<<"$1"
	# read drops a trailing empty field, so count the commas as well.
	if [ "${#commas}" -ne 3 ] || [ "${#parts[@]}" -ne 4 ]; then
		BOUNDS_ERR="-bounds wants west,south,east,north: four numbers, got '$1'"
		return 1
	fi
	local p
	for p in "${parts[@]}"; do
		if ! is_number "$p"; then
			BOUNDS_ERR="-bounds: '$p' is not a number"
			return 1
		fi
	done
	WEST=${parts[0]} SOUTH=${parts[1]} EAST=${parts[2]} NORTH=${parts[3]}
	if ! num_within "$WEST" 180 || ! num_within "$EAST" 180; then
		BOUNDS_ERR="-bounds: longitude must be within +-180"
		return 1
	fi
	if ! num_within "$SOUTH" 90 || ! num_within "$NORTH" 90; then
		BOUNDS_ERR="-bounds: latitude must be within +-90"
		return 1
	fi
	if ! num_lt "$WEST" "$EAST"; then
		BOUNDS_ERR="-bounds: west must be less than east"
		return 1
	fi
	if ! num_lt "$SOUTH" "$NORTH"; then
		BOUNDS_ERR="-bounds: south must be less than north"
		return 1
	fi
}

# cell_range prints "lon0 lon1 lat0 lat1": the west and south edges of the
# first and last 1 degree cells overlapping the bounds. A cell overlaps when
# its west edge is below the east bound and its east edge is above the west
# bound, so an east bound on a whole degree does not take in the next cell.
# The last cell is clamped to 179 and 89 so 180 and 90 stay on the grid.
cell_range() {
	local lon0 lon1 lat0 lat1
	lon0=$(floor_int "$WEST")
	lon1=$(($(ceil_int "$EAST") - 1))
	lat0=$(floor_int "$SOUTH")
	lat1=$(($(ceil_int "$NORTH") - 1))
	[ "$lon0" -gt -180 ] || lon0=-180
	[ "$lon1" -lt 179 ] || lon1=179
	[ "$lat0" -gt -90 ] || lat0=-90
	[ "$lat1" -lt 89 ] || lat1=89
	echo "$lon0 $lon1 $lat0 $lat1"
}

# release_dir prints the directory release $2's cell files go in under the
# output directory $1: <out>/<release>.
release_dir() {
	printf '%s/%s\n' "${1%/}" "$2"
}

# sql_quote prints $1 as the body of a single-quoted SQL string.
sql_quote() {
	printf '%s' "$1" | sed "s/'/''/g"
}

# cell_sql prints the DuckDB script that writes one cell to file $4: the cell's
# west edge $1, south edge $2, Parquet root $3 (already SQL-quoted) and the
# SQL-quoted output path $4. The bbox comparisons let DuckDB skip row groups; the
# centre comparisons are what assign a feature to exactly one cell.
cell_sql() {
	local lon=$1 lat=$2 base=$3 file=$4
	local lon1=$((lon + 1)) lat1=$((lat + 1))
	local where="b.bbox.xmin < $lon1 AND b.bbox.xmax >= $lon AND b.bbox.ymin < $lat1 AND b.bbox.ymax >= $lat
        AND (b.bbox.xmin + b.bbox.xmax) / 2 >= $lon AND (b.bbox.xmin + b.bbox.xmax) / 2 < $lon1
        AND (b.bbox.ymin + b.bbox.ymax) / 2 >= $lat AND (b.bbox.ymin + b.bbox.ymax) / 2 < $lat1"
	# A source with no property is the whole feature's; one with a property is
	# that property's alone.
	local common="b.names.primary AS name, b.height, b.min_height, b.num_floors, b.is_underground,
      list_distinct(list_transform(b.sources, lambda s: s.dataset)) AS sources,
      list_filter(b.sources, lambda s: coalesce(s.property, '') = '')[1].dataset AS outline_source,
      list_filter(b.sources, lambda s: s.property = '/properties/height')[1].dataset AS height_source,
      ST_AsGeoJSON(b.geometry)::JSON AS geometry"
	local setup="INSTALL spatial; LOAD spatial;"
	case $base in
	s3://* | http://* | https://*)
		setup="INSTALL httpfs; LOAD httpfs; $setup SET s3_region='us-west-2';"
		;;
	esac
	cat <<EOF
$setup
COPY (
    SELECT b.id, 'building' AS type, NULL::VARCHAR AS building_id,
      $common,
      b.has_parts, b.subtype, b.class
    FROM read_parquet('$base/type=building/*', hive_partitioning = 1) AS b
    WHERE $where
  UNION ALL
    SELECT b.id, 'building_part' AS type, b.building_id,
      $common,
      NULL::BOOLEAN AS has_parts, NULL::VARCHAR AS subtype, NULL::VARCHAR AS class
    FROM read_parquet('$base/type=building_part/*', hive_partitioning = 1) AS b
    WHERE $where
) TO '$file' (FORMAT json, COMPRESSION gzip);
EOF
}

# fail_cell removes the temp file of a failed cell and reports why.
fail_cell() {
	rm -f "$3"
	CURRENT_TMP=
	echo "c_${1}_${2}: FAILED after $((SECONDS - $4))s: $5" >&2
}

# extract_cell writes <dir>/c_<lon>_<lat>.ndjson.gz for one cell, where <dir>
# is the release's directory, and prints a line of progress. It returns 1 if
# DuckDB fails, leaving no file for the cell.
extract_cell() {
	local lon=$1 lat=$2 base=$3 dir=$4
	local final="$dir/c_${lon}_${lat}.ndjson.gz"
	local tmp="$final.tmp" start=$SECONDS rows
	if [ -e "$final" ]; then
		echo "c_${lon}_${lat}: exists, skipped"
		return 0
	fi
	rm -f "$tmp"
	CURRENT_TMP=$tmp
	# The caller runs this function on the left of ||, which turns set -e off
	# in its whole body, so every step below is checked by hand.
	if ! duckdb -csv -noheader -c "$(cell_sql "$lon" "$lat" "$base" "$(sql_quote "$tmp")")" >/dev/null; then
		fail_cell "$lon" "$lat" "$tmp" "$start" "duckdb failed"
		return 1
	fi
	# DuckDB may write no file for a COPY of zero rows; an empty gzip stream
	# marks the cell as done.
	if [ ! -e "$tmp" ] && ! gzip -c </dev/null >"$tmp"; then
		fail_cell "$lon" "$lat" "$tmp" "$start" "cannot write the empty file"
		return 1
	fi
	if ! gzip -t "$tmp"; then
		fail_cell "$lon" "$lat" "$tmp" "$start" "output is not valid gzip"
		return 1
	fi
	if ! rows=$(gzip -dc "$tmp" | wc -l | tr -d ' '); then
		fail_cell "$lon" "$lat" "$tmp" "$start" "cannot count rows"
		return 1
	fi
	if ! mv "$tmp" "$final"; then
		fail_cell "$lon" "$lat" "$tmp" "$start" "cannot rename to $final"
		return 1
	fi
	CURRENT_TMP=
	echo "c_${lon}_${lat}: $rows rows in $((SECONDS - start))s"
}

CURRENT_TMP=
# on_signal removes a half-written cell before the script is interrupted.
on_signal() {
	[ -z "$CURRENT_TMP" ] || rm -f "$CURRENT_TMP"
	exit 130
}

# self_test checks the pure arithmetic: flooring negatives, cell ranges and
# argument validation. It does not touch DuckDB or the network.
self_test() {
	local failures=0
	check() { # check <name> <got> <want>
		if [ "$2" != "$3" ]; then
			echo "FAIL $1: got '$2', want '$3'" >&2
			failures=$((failures + 1))
		fi
	}
	for pair in -74.30:-75 -74.0:-74 -74:-74 -73.5:-74 -0.5:-1 -0:0 0:0 0.5:0 0.999:0 1:1 -180:-180 179.5:179; do
		check "floor ${pair%%:*}" "$(floor_int "${pair%%:*}")" "${pair##*:}"
	done
	for pair in -73.45:-73 -74.0:-74 -0.5:0 0.5:1 41.15:42 180:180; do
		check "ceil ${pair%%:*}" "$(ceil_int "${pair%%:*}")" "${pair##*:}"
	done
	for s in 5 -5 +5 5. .5 -74.30 0; do
		is_number "$s" || check "is_number $s" no yes
	done
	for s in "" - . abc 1e5 1,2 --5 5-; do
		! is_number "$s" || check "is_number '$s'" yes no
	done
	parse_bounds "-74.30,40.45,-73.45,41.15" || check "bounds nyc" "$BOUNDS_ERR" ok
	check "range nyc" "$(cell_range)" "-75 -74 40 41"
	parse_bounds "-74.0,41,-73.0,42" || check "bounds whole" "$BOUNDS_ERR" ok
	check "range whole degrees" "$(cell_range)" "-74 -74 41 41"
	parse_bounds "-0.5,-0.5,0.5,0.5" || check "bounds origin" "$BOUNDS_ERR" ok
	check "range origin" "$(cell_range)" "-1 0 -1 0"
	parse_bounds "0.5,0.5,0.6,0.6" || check "bounds small" "$BOUNDS_ERR" ok
	check "range small" "$(cell_range)" "0 0 0 0"
	parse_bounds "-180,-90,180,90" || check "bounds world" "$BOUNDS_ERR" ok
	check "range world" "$(cell_range)" "-180 179 -90 89"
	for bad in "" "1,2,3" "1,2,3,4,5" "a,2,3,4" "3,2,1,4" "1,4,3,2" "1,2,1,4" "1,2,3,2" "-181,0,0,1" "0,0,181,1" "0,-91,1,0" "0,0,1,91" "-74.3,,-73,41" "1,2,3,4," ",1,2,3" "1,2,3,4,,"; do
		if parse_bounds "$bad" 2>/dev/null; then
			check "bad bounds '$bad'" accepted rejected
		fi
	done
	check "sql_quote" "$(sql_quote "a'b")" "a''b"
	check "release dir" "$(release_dir extract 2026-11-18.0)" "extract/2026-11-18.0"
	check "release dir, trailing slash" "$(release_dir /data/overture/ 2026-11-18.0)" "/data/overture/2026-11-18.0"
	check "release dir, root" "$(release_dir / 2026-11-18.0)" "/2026-11-18.0"
	if [ "$failures" -ne 0 ]; then
		echo "$PROG: self-test: $failures failure(s)" >&2
		return 1
	fi
	echo "$PROG: self-test ok"
}

main() {
	local release="" bounds="" out=""
	while [ $# -gt 0 ]; do
		case $1 in
		-h | -help | --help)
			usage
			exit 0
			;;
		--self-test)
			self_test
			exit $?
			;;
		-release | --release | -bounds | --bounds | -out | --out)
			[ $# -ge 2 ] || die "$1 needs a value"
			case $1 in
			-release | --release) release=$2 ;;
			-bounds | --bounds) bounds=$2 ;;
			*) out=$2 ;;
			esac
			shift 2
			;;
		*) die "unknown argument '$1'" ;;
		esac
	done
	[ -n "$release" ] || die "-release is required"
	[[ $release =~ ^[A-Za-z0-9._-]+$ ]] || die "-release '$release' has characters outside A-Za-z0-9._-"
	[ -n "$bounds" ] || die "-bounds is required"
	[ -n "$out" ] || die "-out is required"
	BOUNDS_ERR=
	parse_bounds "$bounds" || die "$BOUNDS_ERR"
	command -v duckdb >/dev/null 2>&1 || {
		echo "$PROG: the duckdb CLI is not on PATH; install it from https://duckdb.org/docs/installation" >&2
		exit 1
	}

	local base=${OVERTURE_BASE:-s3://overturemaps-us-west-2/release/$release/theme=buildings}
	base=${base%/}
	local dir
	dir=$(release_dir "$out" "$release")
	mkdir -p "$dir"
	trap on_signal INT TERM

	local lon0 lon1 lat0 lat1 lon lat failed=0 cells=0
	read -r lon0 lon1 lat0 lat1 <<<"$(cell_range)"
	echo "release $release, $(((lon1 - lon0 + 1) * (lat1 - lat0 + 1))) cell(s), lon $lon0..$lon1, lat $lat0..$lat1, from $base into $dir"
	local start=$SECONDS
	for ((lat = lat0; lat <= lat1; lat++)); do
		for ((lon = lon0; lon <= lon1; lon++)); do
			cells=$((cells + 1))
			extract_cell "$lon" "$lat" "$(sql_quote "$base")" "$dir" || failed=$((failed + 1))
		done
	done
	echo "$cells cell(s), $failed failed, $((SECONDS - start))s total"
	[ "$failed" -eq 0 ] || exit 1
}

main "$@"
