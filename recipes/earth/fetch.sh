#!/bin/sh
# Download the inputs for the whole-Earth recipes into data/ and verify
# them. Files already present and intact are left alone.
#
#   sh fetch.sh          everything, about 142 MB
#   sh fetch.sh basic    only what bluemarble.json and naturalearth.json need, about 37 MB
set -eu
cd "$(dirname "$0")"
mkdir -p data

get() { # name sha256 url
	if [ -f "data/$1" ] && echo "$2  data/$1" | shasum -a 256 -c - >/dev/null 2>&1; then
		echo "have $1"
		return
	fi
	echo "fetching $1"
	curl -fL --retry 3 -o "data/$1.part" "$3"
	echo "$2  data/$1.part" | shasum -a 256 -c - >/dev/null || {
		echo "$1: checksum differs from the one recorded here; the publisher may have updated it" >&2
		exit 1
	}
	mv "data/$1.part" "data/$1"
}

ne=https://raw.githubusercontent.com/nvkelso/natural-earth-vector/master/geojson
natural() { # name sha256
	get "$1.geojson" "$2" "$ne/$1.geojson"
}

get world.topo.bathy.200412.3x21600x10800.jpg \
	3006c58b1272362db0a8c2df02dc07cea4b12dfe820b7dc4a159a075caf5d4d4 \
	https://assets.science.nasa.gov/content/dam/science/esd/eo/images/bmng/bmng-topography-bathymetry/december/world.topo.bathy.200412.3x21600x10800.jpg

natural ne_50m_land e874b27a51d146452be360cafb3cc50c86001074a67d534113e6534682f9826b
natural ne_50m_lakes d350b75978b26fe839b797c2c529b2fb8f47fb3983c03f4964e36d5df9378a52
natural ne_50m_coastline 271f1c4c1908312bac6b29d158ea1356544beafc129f260005300913aa5ea283
natural ne_50m_populated_places da4662b7bbfeb897d02f228c5839131dce27acff5717630f91ccff4f67828ee7

[ "${1:-}" = basic ] && exit 0

# The toon Earth: three scales, ice, depth bands, rivers, borders, urban areas.
natural ne_10m_admin_0_boundary_lines_land 74d9c16229c095fde65943a9919e337682f044bcebccb120764f38edf3b70f4a
natural ne_10m_antarctic_ice_shelves_lines 0106dc9dce33da3c933a8d84e6b658ccebed017b101ea53e6d91e87e0e3a013b
natural ne_10m_antarctic_ice_shelves_polys 8f9bf62368695f5664b5fcd9bc0e2baea66da295aea014ce0e9cf510f209898d
natural ne_10m_bathymetry_H_3000 28fda8b34dfb8615f9644bff3e56c184501e21dccb807d428432e56d8dac0cf5
natural ne_10m_bathymetry_K_200 5c6c182da8608153ea2dce22dfb32c987e5390e0bd4a122266143ba181a7b636
natural ne_10m_coastline 6f75ae0e0de157b14946e2255eb1f5486d9a13819032e26d4610852d296788f6
natural ne_10m_glaciated_areas 04fd2303d5f0ece2cf482af19d06731d745db9690501d7b0a2a4b7fe23a7726f
natural ne_10m_lakes 2d036f53dedec578001c5c30c2959ee7d4eebc1306900fa4367c49929ec8f2d9
natural ne_10m_land 1ac90796408bc6ad6911d69448485d3c4dbf2190370080368a09976e1c9f7416
natural ne_10m_populated_places 9b8e3de09048ef00dfc70357dbb9fa324493f214b5e0ae4daf1aa79a8d10116b
natural ne_10m_rivers_lake_centerlines bb854a900ecbd3b408df46d5e16e3e0f974ba55993f9d8b5c26e855273c0905a
natural ne_10m_urban_areas 5136ffd816a9b28c0f295e6797b4c03eaa421be80d78b90f542db4a932dd4497
natural ne_110m_coastline 851f581ff5ffb844deed8ae1a9ce22e3c4bb3d74fa342cadb5d8e39b41ae7c3c
natural ne_110m_glaciated_areas e61e3f45e22f087f861ac2fda6258fc15c849a216d74c27ccf0164eeafbd950a
natural ne_110m_lakes eb02ecc86c82004fccbf979058bfabbbd6c2d07968c7844d38eb1c9152d2ffc9
natural ne_110m_land 9e0729ee253ca7d7a5c4ae9395fb1902264c5377c52e224d13dd85010e2835d9
natural ne_50m_admin_0_boundary_lines_land 2faac4f6b34386f3d21b6e018cf151f241f00e5c936d44dd17d7d9bfb147fa48
natural ne_50m_antarctic_ice_shelves_lines 549eabb5a2e2913f1dfde976871c0cf2bbc62eea0b24a2a293fa3faa185f830d
natural ne_50m_antarctic_ice_shelves_polys fedf866d20e20e37d037fa19968b6d3022fbe5323fd8728527b0f0ddb547e790
natural ne_50m_glaciated_areas c7a097b4b8e0d360dc82c90ab20c34b78aa5939a5ec8ab157c18945938e9c0a7
natural ne_50m_urban_areas f134958140343a8e156d47805e4d0c362e244c194408c9d1a8e80e132fc67b48
