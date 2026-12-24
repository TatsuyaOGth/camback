package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/TatsuyaOGth/camback/internal/applog"
	"github.com/TatsuyaOGth/camback/internal/camera"
	"github.com/TatsuyaOGth/camback/internal/config"
	"github.com/TatsuyaOGth/camback/internal/eject"
	"github.com/TatsuyaOGth/camback/internal/execute"
	"github.com/TatsuyaOGth/camback/internal/exifscan"
	"github.com/TatsuyaOGth/camback/internal/hashing"
	"github.com/TatsuyaOGth/camback/internal/media"
	"github.com/TatsuyaOGth/camback/internal/meta"
	"github.com/TatsuyaOGth/camback/internal/plan"
	"github.com/TatsuyaOGth/camback/internal/source"
	"github.com/TatsuyaOGth/camback/internal/transport"
	"github.com/TatsuyaOGth/camback/internal/transport/local"
	"github.com/TatsuyaOGth/camback/internal/transport/sftp"
)

type runOpts struct {
	source   string
	camera   string
	verify   string
	jobs     optInt
	conflict string
	exifChk  string
	noCache  bool
	dryRun   bool
	yes      bool
	eject    bool
	verbose  bool
}

// register adds the run flags to cmd. The same flags live on both the root
// command and "run", so "camback --dry-run" and "camback run --dry-run" work.
func (o *runOpts) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&o.source, "source", "", "use this directory instead of detecting a card")
	f.StringVar(&o.camera, "camera", "", "camera id, only used when no file has EXIF Make/Model")
	f.StringVar(&o.verify, "verify", "", `"hash" (default) or "size"`)
	f.VarP(&o.jobs, "jobs", "j", fmt.Sprintf("files to transfer at the same time, 1-%d (default: defaults.jobs in the config, else %d)", config.MaxJobs, config.DefaultJobs))
	f.StringVar(&o.conflict, "on-conflict", "", `when a different file with the same name is on the destination: "abort" (default), "skip" or "rename" (default: defaults.on_conflict in the config)`)
	f.StringVar(&o.exifChk, "exif-check", "", `media files whose EXIF is read to find the camera: "all" (default) or "sample" (the first and last of each extension in each folder; default: defaults.exif_check in the config)`)
	f.BoolVar(&o.noCache, "no-exif-cache", false, "read every file's EXIF from the card, without using or saving the EXIF cache")
	f.BoolVar(&o.dryRun, "dry-run", false, "show the plan and exit")
	f.BoolVarP(&o.yes, "yes", "y", false, "do not ask before transferring")
	f.BoolVar(&o.eject, "eject", false, "eject the card after a successful run without asking")
	f.BoolVarP(&o.verbose, "verbose", "v", false, "list every NEW file")
}

// optInt is an int flag that remembers whether it was given, so that an
// explicit 0 is rejected instead of meaning "not given".
type optInt struct {
	n   int
	set bool
}

func (o *optInt) String() string {
	if !o.set {
		return ""
	}
	return strconv.Itoa(o.n)
}

func (o *optInt) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	o.n, o.set = n, true
	return nil
}

func (o *optInt) Type() string { return "int" }

// dialFunc is replaced in tests.
var dialFunc = func(ctx context.Context, r config.Remote, p sftp.Prompter) (transport.Transport, error) {
	return sftp.Dial(ctx, r, p)
}

// connect opens the remote, whichever type it is.
func (a *app) connect(ctx context.Context, r config.Remote) (transport.Transport, error) {
	if !r.IsLocal() {
		return dialFunc(ctx, r, a.prompt)
	}
	c, err := local.Open(r.Root)
	if err != nil {
		return nil, err // not a nil *Client inside a non-nil interface
	}
	return c, nil
}

// location says where p on r is, for the user.
func location(r config.Remote, p transport.Path) string {
	if r.IsLocal() {
		return local.OSPath(r.Root, p)
	}
	return r.String() + " " + p.String()
}

// logPlace is what the messages about log_dir call the remote.
func logPlace(r config.Remote) string {
	if r.IsLocal() {
		return "the destination"
	}
	return "the NAS"
}

// checkNotInSource refuses a local destination inside the source: each run
// would back up the backup again.
func checkNotInSource(r config.Remote, dest transport.Path, source string) error {
	if !r.IsLocal() {
		return nil
	}
	d := local.OSPath(r.Root, dest)
	rel, err := filepath.Rel(realPath(source), realPath(d))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil // Rel fails for different drives
	}
	return fmt.Errorf("the destination %s is inside the source %s", d, source)
}

// realPath resolves the symbolic links in the part of p that exists.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if parent := filepath.Dir(p); parent != p {
		return filepath.Join(realPath(parent), filepath.Base(p))
	}
	return p
}

func (a *app) run(ctx context.Context, o *runOpts) error {
	out := a.stdout
	cfg, cfgPath, err := a.loadConfig(false)
	if err != nil {
		return err
	}
	verify := cfg.Defaults.Verify
	if o.verify != "" {
		verify = o.verify
	}
	if verify != config.VerifyHash && verify != config.VerifySize {
		return fmt.Errorf("--verify must be %q or %q", config.VerifyHash, config.VerifySize)
	}
	jobs := cfg.Defaults.Jobs
	if o.jobs.set {
		jobs = o.jobs.n
	}
	if jobs < 1 || jobs > config.MaxJobs {
		return fmt.Errorf("--jobs must be between 1 and %d", config.MaxJobs)
	}
	onConflict := cfg.Defaults.OnConflict
	if o.conflict != "" {
		onConflict = o.conflict
	}
	if !config.ValidOnConflict(onConflict) {
		return fmt.Errorf("--on-conflict must be %q, %q or %q", config.OnConflictAbort, config.OnConflictSkip, config.OnConflictRename)
	}
	exifCheck := cfg.Defaults.ExifCheck
	if o.exifChk != "" {
		exifCheck = o.exifChk
	}
	if !config.ValidExifCheck(exifCheck) {
		return fmt.Errorf("--exif-check must be %q or %q", config.ExifCheckAll, config.ExifCheckSample)
	}
	if err := meta.Check(); err != nil {
		return err
	}
	warn := func(s string) { fmt.Fprintln(a.stderr, "Warning:", s) }

	root, label, detected, err := a.pickSource(o.source)
	if err != nil {
		return err
	}
	files, err := source.Scan(root, cfg.Defaults.Exclude)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Config : %s\n", cfgPath)
	fmt.Fprintf(out, "Source : %s  (volume %q, %s)\n", root, label, plural(len(files), "file"))
	if len(files) == 0 {
		fmt.Fprintln(out, "Nothing on the card.")
		return nil
	}

	mediaSet := media.NewSet(cfg.Defaults.MediaExtensions)
	var mediaFiles []source.File
	for _, f := range files {
		if mediaSet.IsMedia(f.Rel) {
			mediaFiles = append(mediaFiles, f)
		}
	}
	scanOpt := exifscan.Options{Volume: label, Sample: exifCheck == config.ExifCheckSample, Warn: warn}
	if cfg.Defaults.ExifCacheEnabled() && !o.noCache {
		if dir, err := exifscan.Dir(); err != nil {
			warn(fmt.Sprintf("EXIF cache disabled: %v", err))
		} else {
			scanOpt.CacheDir = dir
		}
	}
	scan, err := exifscan.Scan(ctx, root, mediaFiles, scanOpt)
	if err != nil {
		return err
	}
	res, err := camera.Resolve(cfg, scan.Infos, label, o.camera)
	if err != nil {
		return err
	}
	cam := res.Camera
	fmt.Fprintf(out, "Camera : %s  (%s)\n", cam.ID, describeCamera(res, scan, len(mediaFiles)))
	remote := cfg.Remotes[cam.Remote]
	fmt.Fprintf(out, "Dest   : %s\n", location(remote, transport.Path(cam.Dest)))
	if err := checkNotInSource(remote, transport.Path(cam.Dest), root); err != nil {
		return err
	}

	t, err := a.connect(ctx, remote)
	if err != nil {
		return err
	}
	defer t.Close()

	p, err := plan.Build(ctx, t, transport.Path(cam.Dest), files, plan.Options{
		IsMedia:    mediaSet.IsMedia,
		OnConflict: onConflict,
		RemoteHash: hashing.NewRemoteHasher(t, warn).Sum,
	})
	if err != nil {
		return err
	}
	printPlan(out, p, o.verbose)

	if n, _ := p.Count(plan.Conflict); n > 0 {
		hint := ""
		if onConflict == config.OnConflictAbort {
			hint = "; to go on without them, use --on-conflict skip or rename"
		}
		return &ExitError{Code: ExitConflict, Err: fmt.Errorf(
			"aborted: %s conflicting with the destination; nothing was transferred%s", plural(n, "file"), hint)}
	}
	if o.dryRun {
		fmt.Fprintln(out, "Dry run: nothing was transferred.")
		return nil
	}

	skipped := p.Filter(plan.Skip)
	todo := p.Filter(plan.New, plan.Rename)
	if len(todo) == 0 && len(skipped) == 0 {
		fmt.Fprintln(out, "Nothing to transfer: everything is already on the destination.")
		if s := a.sendPendingLogs(ctx, t, cam.Remote, remote); s != "" {
			fmt.Fprintln(out, s)
		}
		return a.maybeEject(root, detected, o.eject)
	}
	var total int64
	for _, it := range todo {
		total += it.File.Size
	}
	if len(todo) > 0 && !o.yes {
		q := fmt.Sprintf("Transfer %s (%s)?", plural(len(todo), "file"), humanBytes(total))
		if len(skipped) > 0 {
			q = fmt.Sprintf("Transfer %s (%s), skipping %d?", plural(len(todo), "file"), humanBytes(total), len(skipped))
		}
		ok, err := a.prompt.Confirm(q)
		if errors.Is(err, errNotInteractive) {
			return fmt.Errorf("%w; pass --yes to transfer without asking", err)
		}
		if err != nil {
			return err
		}
		if !ok {
			return &ExitError{Code: ExitCanceled, Err: errors.New("cancelled; nothing was transferred")}
		}
	}

	lg, err := applog.Open()
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer lg.Close()
	logger := lg.Logger
	newN, newB := p.Count(plan.New)
	renN, renB := p.Count(plan.Rename)
	sameN, _ := p.Count(plan.Same)
	logger.Info("start", "hostname", lg.Host, "os", runtime.GOOS, "version", Version, "source", root, "volume", label, "camera", cam.ID, "method", string(res.Method),
		"remote", remote.String(), "dest", cam.Dest,
		"new", newN, "new_bytes", newB, "rename", renN, "rename_bytes", renB, "same", sameN, "skip", len(skipped),
		"on_conflict", onConflict, "verify", verify, "jobs", jobs,
		"exif_check", exifCheck, "exif_checked", len(scan.Infos), "exif_cached", scan.Cached, "exif_skipped", scan.Skipped)
	for _, it := range skipped {
		logger.Warn("skipped", "file", it.File.Rel, "dest", it.Dest.String(), "reason", it.Reason)
	}
	if len(todo) == 0 {
		// Only skipped files: the log still records that they are on the card only.
		logger.Info("end", "files", 0, "bytes", 0, "ok", true)
		fmt.Fprintf(out, "Nothing to transfer.\n%s\n", a.saveLog(ctx, lg, t, cam.Remote, remote))
		warnSkipped(a.stderr, skipped)
		return a.maybeEject(root, detected, o.eject)
	}

	fileMode, dirMode := modes(remote)
	result, err := execute.Run(ctx, t, p, execute.Options{
		Verify:   verify,
		Jobs:     jobs,
		FileMode: fileMode,
		DirMode:  dirMode,
		Logger:   logger,
		Progress: newProgress(a.stderr),
		Warn:     warn,
	})
	if result != nil {
		logger.Info("end", "files", result.Files, "bytes", result.Bytes, "verify_method", result.VerifyMethod, "ok", err == nil)
	}
	if err != nil {
		done := 0
		if result != nil {
			done = result.Files
		}
		fmt.Fprintf(a.stderr, "Transferred %d of %d files before stopping.\n%s\n", done, len(todo), a.saveLog(ctx, lg, t, cam.Remote, remote))
		switch {
		case errors.Is(err, context.Canceled):
			return &ExitError{Code: ExitCanceled, Err: errors.New("interrupted")}
		case errors.Is(err, execute.ErrConflict):
			return &ExitError{Code: ExitConflict, Err: err}
		}
		return err
	}
	fmt.Fprintf(out, "Done: %s (%s), verified by %s.\n%s\n",
		plural(result.Files, "file"), humanBytes(result.Bytes), result.VerifyMethod, a.saveLog(ctx, lg, t, cam.Remote, remote))
	warnSkipped(a.stderr, skipped)
	return a.maybeEject(root, detected, o.eject)
}

// logUploadTimeout bounds how long the end of a run waits for the NAS to
// take the log, for when the connection died during the transfer. A copy
// cut off by it can leave a temporary file in log_dir.
var logUploadTimeout = 30 * time.Second

// saveLog closes the log and copies it to the remote's log_dir, if set,
// and returns the lines that say where the log is. A failed copy is only a
// warning: the log is still on this PC, and a later run sends it. After a
// copy that worked, the logs of earlier runs that are still unsent follow.
func (a *app) saveLog(ctx context.Context, lg *applog.Log, t transport.Transport, name string, r config.Remote) string {
	if err := lg.Close(); err != nil {
		fmt.Fprintln(a.stderr, "Warning: close log:", err)
	}
	lines := "Log: " + lg.Path
	if r.LogDir == "" {
		return lines
	}
	fileMode, dirMode := modes(r)
	dest := lg.RemotePath(r.LogDir)
	done := make(chan error, 1)
	go func() { done <- applog.Upload(t, lg.Path, dest, fileMode, dirMode) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(logUploadTimeout):
		err = fmt.Errorf("%s did not answer within %v", logPlace(r), logUploadTimeout)
	}
	if err != nil {
		next := "the next run that connects will send it"
		if qerr := queueLog(lg, name); qerr != nil {
			next = fmt.Sprintf("it will not be sent later either: %v", qerr)
		}
		fmt.Fprintf(a.stderr, "Warning: the log was not copied to %s (log_dir): %v; %s\n", logPlace(r), err, next)
		return lines
	}
	if r.IsLocal() {
		lines += "\nLog on the destination: " + local.OSPath(r.Root, dest)
	} else {
		lines += "\nLog on the NAS: " + dest.String()
	}
	if s := a.sendPendingLogs(ctx, t, name, r); s != "" {
		lines += "\n" + s
	}
	return lines
}

// queueLog records that lg still has to be copied to the remote's log_dir.
func queueLog(lg *applog.Log, remote string) error {
	dir, err := applog.OutboxDir()
	if err != nil {
		return err
	}
	return applog.Outbox{Dir: dir}.Add(lg, remote)
}

// pendingLogsTimeout bounds how long a run spends on the logs of earlier
// runs, however many there are. The rest waits for the next run.
var pendingLogsTimeout = 30 * time.Second

// sendPendingLogs copies the logs that earlier runs could not copy to the
// remote's log_dir, and returns a line saying how many it sent ("" if none).
// Like saveLog it never fails the run.
func (a *app) sendPendingLogs(ctx context.Context, t transport.Transport, name string, r config.Remote) string {
	if r.LogDir == "" || ctx.Err() != nil {
		return ""
	}
	dir, err := applog.OutboxDir()
	if err != nil {
		return "" // nothing can have been queued
	}
	box := applog.Outbox{Dir: dir}
	pending, err := box.List(name)
	if err != nil {
		fmt.Fprintln(a.stderr, "Warning: cannot read the list of unsent logs:", err)
		return ""
	}
	if len(pending) == 0 {
		return ""
	}

	fileMode, dirMode := modes(r)
	sctx, cancel := context.WithTimeout(ctx, pendingLogsTimeout)
	defer cancel()
	var sent atomic.Int64
	done := make(chan error, 1)
	go func() {
		var first error
		for _, p := range pending {
			if sctx.Err() != nil {
				break
			}
			if err := box.Send(t, p, r.LogDir, fileMode, dirMode); err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			sent.Add(1)
		}
		done <- first
	}()
	select {
	case err = <-done:
	case <-sctx.Done(): // the transport cannot be interrupted: leave it behind
	}
	n := int(sent.Load())
	if left := len(pending) - n; left > 0 && ctx.Err() == nil {
		if err == nil {
			err = fmt.Errorf("stopped after %v", pendingLogsTimeout)
		}
		fmt.Fprintf(a.stderr, "Warning: %s of earlier runs not copied to %s (log_dir): %v; the next run that connects will try again\n", plural(left, "log"), logPlace(r), err)
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("Sent %s of earlier runs to %s.", plural(n, "log"), logPlace(r))
}

// modes returns the permissions for what camback creates on r; 0 leaves
// them to the server.
func modes(r config.Remote) (file, dir fs.FileMode) {
	if r.FileMode != nil {
		file = *r.FileMode
	}
	if r.DirMode != nil {
		dir = *r.DirMode
	}
	return file, dir
}

// pickSource returns the card root, its volume label, and whether it was
// detected automatically (only detected cards are offered for ejection).
func (a *app) pickSource(flag string) (root, label string, detected bool, err error) {
	if flag != "" {
		abs, err := filepath.Abs(flag)
		if err != nil {
			return "", "", false, err
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return "", "", false, err
		}
		if !fi.IsDir() {
			return "", "", false, fmt.Errorf("--source %s is not a directory", abs)
		}
		return abs, source.VolumeLabel(abs), false, nil
	}
	cands := source.Detect()
	switch len(cands) {
	case 0:
		return "", "", false, errors.New("no memory card with a DCIM folder was found; use --source <path>")
	case 1:
		return cands[0].Root, cands[0].Label, true, nil
	}
	opts := make([]string, len(cands))
	for i, c := range cands {
		opts[i] = fmt.Sprintf("%s  (%s)", c.Root, c.Label)
	}
	i, err := a.prompt.Choose("Several memory cards were found:", opts)
	if err != nil {
		return "", "", false, fmt.Errorf("choose a card: %w; use --source <path>", err)
	}
	return cands[i].Root, cands[i].Label, true, nil
}

func (a *app) maybeEject(root string, detected, force bool) error {
	if !detected {
		return nil
	}
	if !force {
		ok, err := a.prompt.Confirm("Eject " + root + "?")
		if err != nil || !ok {
			return nil // not ejecting is never an error
		}
	}
	if err := eject.Eject(root); err != nil {
		fmt.Fprintln(a.stderr, "Warning: eject failed:", err)
		return nil
	}
	fmt.Fprintln(a.stdout, "Ejected", root)
	return nil
}

// describeCamera says how the camera was chosen, for the "Camera :" line.
func describeCamera(res *camera.Result, scan *exifscan.Result, media int) string {
	var notes []string
	if scan.Cached > 0 {
		notes = append(notes, fmt.Sprintf("%d from the EXIF cache", scan.Cached))
	}
	if scan.Skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d not checked: exif_check = sample", scan.Skipped))
	}
	var s string
	switch {
	case res.Method != camera.ByEXIF && scan.Skipped > 0:
		s = fmt.Sprintf("by %s; no checked file has EXIF Make/Model", res.Method)
	case res.Method != camera.ByEXIF:
		s = fmt.Sprintf("by %s; no file has EXIF Make/Model", res.Method)
	case scan.Skipped > 0:
		s = fmt.Sprintf("EXIF matched %d of %d checked out of %s", res.Matched, media-scan.Skipped, plural(media, "media file"))
	default:
		s = fmt.Sprintf("EXIF matched %d of %s", res.Matched, plural(media, "media file"))
	}
	if len(notes) > 0 {
		s += "; " + strings.Join(notes, ", ")
	}
	return s
}
