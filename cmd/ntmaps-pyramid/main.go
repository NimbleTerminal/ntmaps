// Command ntmaps-pyramid bakes an offline tile pyramid into a PMTiles
// archive, with a provenance file, from a job described in JSON.
//
//	ntmaps-pyramid plan  job.json           count the tiles; fetch nothing
//	ntmaps-pyramid bake  [flags] job.json   fetch and write the archive
//	ntmaps-pyramid check file.provenance.json
//
// A job names a plan (a focus pyramid, boxes, or both), a source, and any
// fallback sources. See the package documentation of
// nimbleterminal.dev/ntmaps/tile/pyramid and this repository's README.
//
// You are responsible for the terms of the service you point this at.
// Many public tile servers forbid bulk downloads. The defaults are two
// requests at a time and two a second.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pyramid"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage:
  ntmaps-pyramid plan  [-bytes-per-tile n] job.json
  ntmaps-pyramid bake  [-o dir] [-cache dir] [-no-cache] [-quiet] job.json
  ntmaps-pyramid check file.provenance.json
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "plan":
		err = runPlan(args[1:], stdout, stderr)
	case "bake":
		err = runBake(ctx, args[1:], stdout, stderr)
	case "check":
		err = runCheck(args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "ntmaps-pyramid: unknown command %q\n%s", args[0], usage)
		return 2
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprint(stderr, usage)
		return 2
	}
	fmt.Fprintln(stderr, "ntmaps-pyramid:", err)
	return 1
}

var errUsage = errors.New("usage")

func loadJob(path string) (jobFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return jobFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxJobBytes+1))
	if err != nil {
		return jobFile{}, err
	}
	j, err := parseJob(data)
	if err != nil {
		return jobFile{}, fmt.Errorf("%s: %w", path, err)
	}
	return j, nil
}

// typicalBytes is a rough size for one 256-pixel tile, for the estimate.
func typicalBytes(e *pyramid.Encode) int64 {
	if e != nil && e.Format == "png" {
		return 60_000
	}
	return 20_000
}

func printSummary(w io.Writer, j jobFile, s pyramid.Summary, perTile int64) {
	fmt.Fprintf(w, "plan %q\n", j.Plan.Name)
	for _, z := range s.PerZoom {
		fmt.Fprintf(w, "  zoom %2d  %7d tiles\n", z.Zoom, z.Tiles)
	}
	fmt.Fprintf(w, "  total    %7d tiles, about %.1f MB at %d bytes a tile (an estimate)\n",
		s.Tiles, float64(s.EstimateBytes(perTile))/1e6, perTile)
	if o := j.Overview; o != nil {
		fmt.Fprintf(w, "  overview %d by %d\n", o.Width, o.Height)
	}
	fmt.Fprintf(w, "  source   %s (%s)\n", j.Source.Name, j.Source.Kind)
	for _, f := range j.Fallbacks {
		fmt.Fprintf(w, "  fallback %s (%s)\n", f.Name, f.Kind)
	}
}

func runPlan(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	perTile := fs.Int64("bytes-per-tile", 0, "average tile size for the estimate; 0 picks a typical one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	j, err := loadJob(fs.Arg(0))
	if err != nil {
		return err
	}
	s, err := j.Plan.Summary()
	if err != nil {
		return err
	}
	if *perTile <= 0 {
		*perTile = typicalBytes(j.Encode)
	}
	printSummary(stdout, j, s, *perTile)
	return nil
}

func runBake(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("bake", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outDir := fs.String("o", ".", "directory for the archive, overview and provenance file")
	cacheDir := fs.String("cache", tile.DefaultDir(), "tile cache directory, which is what lets an interrupted bake resume")
	noCache := fs.Bool("no-cache", false, "fetch everything again and keep nothing")
	quiet := fs.Bool("quiet", false, "no progress on standard error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	j, err := loadJob(fs.Arg(0))
	if err != nil {
		return err
	}
	s, err := j.Plan.Summary()
	if err != nil {
		return err
	}
	if !*quiet {
		printSummary(stderr, j, s, typicalBytes(j.Encode))
	}
	if *noCache {
		*cacheDir = ""
	}
	e := env{dir: filepath.Dir(fs.Arg(0)), userAgent: j.Fetch.UserAgent, cacheDir: *cacheDir}
	job := pyramid.Job{
		Plan:     j.Plan,
		Missing:  j.Missing,
		Encode:   j.Encode,
		Overview: j.Overview,
		Output:   j.Output,
		Fetch: pyramid.Fetch{
			Concurrency: j.Fetch.Concurrency,
			Rate:        j.Fetch.Rate,
			Retries:     j.Fetch.Retries,
			CacheDir:    *cacheDir,
		},
	}
	if job.Source, err = j.Source.open(ctx, e); err != nil {
		return err
	}
	for _, f := range j.Fallbacks {
		src, err := f.open(ctx, e)
		if err != nil {
			return err
		}
		job.Fallbacks = append(job.Fallbacks, src)
	}
	if !*quiet {
		step := max(1, s.Tiles/50)
		job.Progress = func(done, total int) {
			if done%step == 0 || done == total {
				fmt.Fprintf(stderr, "\r  %d / %d tiles", done, total)
				if done == total {
					fmt.Fprintln(stderr)
				}
			}
		}
	}
	res, err := pyramid.Bake(ctx, job)
	if err != nil {
		if !*quiet {
			fmt.Fprintln(stderr)
		}
		return err
	}
	prov, err := res.WriteFiles(*outDir)
	if err != nil {
		return err
	}
	for _, o := range res.Provenance.Outputs {
		fmt.Fprintf(stdout, "%s  %s  %d bytes  sha256 %s\n", o.Role, filepath.Join(*outDir, o.File), o.Bytes, o.SHA256)
	}
	for _, src := range res.Provenance.Sources {
		fmt.Fprintf(stdout, "%s  %s  %d tiles\n", src.Role, src.Name, src.Supplied.Tiles)
	}
	if n := len(res.Provenance.Overzoomed); n > 0 {
		fmt.Fprintf(stdout, "overzoomed  %d tiles no source had, enlarged from shallower ones (listed in the provenance file)\n", n)
	}
	if n := len(res.Provenance.Skipped); n > 0 {
		fmt.Fprintf(stdout, "skipped  %d tiles no source had (listed in the provenance file)\n", n)
	}
	fmt.Fprintf(stdout, "provenance  %s\n", prov)
	return nil
}

func runCheck(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	p, err := pyramid.Check(fs.Arg(0))
	if err != nil {
		return err
	}
	for _, o := range p.Outputs {
		fmt.Fprintf(stdout, "ok  %s  %s  %d bytes  sha256 %s\n", o.Role, o.File, o.Bytes, o.SHA256)
	}
	fmt.Fprintf(stdout, "ok  %d tiles planned, %d skipped, %d overzoomed, the rest present; made by %s\n", p.Tiles.Tiles, len(p.Skipped), len(p.Overzoomed), p.Tool)
	return nil
}
