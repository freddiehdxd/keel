package site

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // posters are JPEG
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/media"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/web"
)

// jobVideo is the job that makes a poster and a web-ready copy of a video.
const jobVideo = "video.process"

// Limits on what the video job will process. They are this site's choice.
const (
	// Pro doubles the free plan's duration. Both share the same size cap.
	defaultVideoMax = 30 * time.Minute
	maxVideoSide    = 4096
	// maxCopyBytes stops a copy that grows beyond what an upload may be.
	maxCopyBytes = 2 << 30
)

// videoMax checks the owner's current access once per processing attempt.
func (a *App) videoMax(ctx context.Context, owner int64) (time.Duration, error) {
	pro, err := a.Pay.Entitled(ctx, owner, PlanPro)
	if err != nil {
		return 0, err
	}
	limit := a.VideoMax
	if limit <= 0 {
		limit = defaultVideoMax
	}
	if pro {
		limit *= 2
	}
	return limit, nil
}

// videoJob is the payload of the video job.
type videoJob struct {
	FileID string `json:"file_id"`
}

// videoUploaded runs when a video upload has passed storage's checks: it
// records the video and writes the job that processes it, in one
// transaction, so there is never one without the other. Storage may call it
// twice for one upload; the second call changes nothing.
func (a *App) videoUploaded(ctx context.Context, f *storage.File) error {
	// The page hides the dropzone while uploads are paused; this is the
	// check that counts, for an upload sent without the page.
	if a.Settings.Bool(ctx, SettingVideosPaused) {
		return errors.New("video uploads are paused")
	}
	title := strings.TrimSpace(strings.TrimSuffix(f.Name, filepath.Ext(f.Name)))
	if title == "" {
		title = "Untitled video"
	}
	// Cut by characters, not bytes: half a character is not valid text and
	// the database would refuse it.
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx,
		`insert into videos (owner_id, file_id, title) values ($1, $2, $3) on conflict (file_id) do nothing`,
		f.Owner, f.ID, title); err != nil {
		return err
	}
	// The file becomes readable a moment after this returns, so the job
	// waits a few seconds before its first try.
	if _, err := a.Jobs.Enqueue(ctx, jobVideo, videoJob{FileID: f.ID},
		jobs.In(tx), jobs.Unique("video:"+f.ID), jobs.At(time.Now().Add(3*time.Second))); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// processVideo is the video job. It downloads the upload, checks it really
// is a video within this site's limits, makes a poster picture and a copy
// every browser can play, and attaches both to the stored file. Running it
// again for the same video only replaces what it made.
func (a *App) processVideo(ctx context.Context, j *jobs.Job) error {
	var in videoJob
	if err := j.Decode(&in); err != nil {
		return err
	}
	var status string
	err := a.Pool.QueryRow(ctx, `select status from videos where file_id = $1`, in.FileID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // deleted while it waited
	}
	if err != nil {
		return err
	}
	// refuse records why this video cannot be processed, in words for the
	// member, and ends the job for good.
	refuse := func(forMember string, cause error) error {
		if _, err := a.Pool.Exec(ctx, `update videos set status = 'failed', error = $2 where file_id = $1`, in.FileID, forMember); err != nil {
			return err
		}
		return jobs.Permanent(cause)
	}

	tools, err := media.Find(a.Media)
	if err != nil {
		// The full message, with how to install ffmpeg, goes to the job
		// record and the log; the member gets a short one.
		return refuse("Video processing is not set up on this server yet.", err)
	}

	f, err := a.Files.File(ctx, in.FileID)
	if errors.Is(err, storage.ErrNotFound) {
		if j.Attempts < j.MaxAttempts {
			return err // not readable yet; try again shortly
		}
		// The upload never became a file (it was refused or cancelled
		// after this job was written). Do not leave it "processing".
		return refuse("This video could not be processed. Please try uploading it again.", err)
	}
	if err != nil {
		return err
	}

	limit, err := a.videoMax(ctx, f.Owner)
	if err != nil {
		return err
	}
	tooLong := func() error {
		duration := limit.String()
		if limit%time.Minute == 0 {
			duration = fmt.Sprintf("%d minutes", limit/time.Minute)
		}
		return refuse("Videos can be at most "+duration+" long.", errors.New("video too long"))
	}

	dir, err := os.MkdirTemp("", "keel-video-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "in"+storage.Extension(f.ContentType))
	if err := a.downloadTo(ctx, f.ID, src); err != nil {
		return err
	}

	info, err := tools.Probe(ctx, src, f.ContentType)
	switch {
	case errors.Is(err, media.ErrUnreadable), errors.Is(err, media.ErrUnsupported):
		return refuse("This file could not be read as a video.", err)
	case err != nil:
		return err
	case !info.HasVideo():
		return refuse("This file has no video in it.", errors.New("no video stream"))
	case info.Duration > limit:
		return tooLong()
	case info.Width > maxVideoSide || info.Height > maxVideoSide:
		return refuse("This video's picture is too large to process.", errors.New("video too large"))
	}

	// The poster: one frame from early in the video.
	poster := filepath.Join(dir, "poster.jpg")
	// From here on the file has been read as a video once, so a failure is
	// as likely the server's (a full disk, too little memory) as the
	// file's: it is tried again, and only after the last try is the member
	// told, in general words, that it did not work.
	if err := tools.Poster(ctx, src, f.ContentType, poster, min(time.Second, info.Duration/2), 1280); err != nil {
		return err
	}
	pw, ph := pictureSize(poster)
	if err := a.attach(ctx, f.ID, storage.FileVariant{Name: "poster", ContentType: "image/jpeg", Width: pw, Height: ph}, poster); err != nil {
		return ignoreGone(err)
	}

	// The copy browsers play.
	play := filepath.Join(dir, "play.mp4")
	// What a file says about its own length cannot be trusted (a video
	// recorded straight from a browser states none), so the copy itself is
	// cut off just past the limit, and a copy that reaches the limit means
	// the original was too long.
	if err := tools.Transcode(ctx, src, f.ContentType, play, media.TranscodeOptions{
		MaxHeight: 720, MaxDuration: limit + time.Second, MaxBytes: maxCopyBytes,
	}); err != nil {
		return err
	}
	made, err := tools.Probe(ctx, play, "video/mp4")
	if err != nil {
		return err
	}
	if made.Duration > limit {
		return tooLong()
	}
	if info.Duration <= 0 {
		info.Duration = made.Duration
	}
	if err := a.attach(ctx, f.ID, storage.FileVariant{Name: "play", ContentType: "video/mp4", Width: made.Width, Height: made.Height}, play); err != nil {
		return ignoreGone(err)
	}

	_, err = a.Pool.Exec(ctx,
		`update videos set status = 'ready', error = '', duration_ms = $2, width = $3, height = $4 where file_id = $1`,
		in.FileID, info.Duration.Milliseconds(), made.Width, made.Height)
	return err
}

// ignoreGone treats "the file was deleted meanwhile" as nothing left to do.
func ignoreGone(err error) error {
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

// downloadTo saves a stored file's bytes under path.
func (a *App) downloadTo(ctx context.Context, id, path string) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := a.Files.Download(ctx, id, out); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// attach stores the file at path as a variant of a stored file.
func (a *App) attach(ctx context.Context, id string, v storage.FileVariant, path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	return a.Files.Attach(ctx, id, v, in, st.Size())
}

// pictureSize returns a picture file's width and height, or zeros.
func pictureSize(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// jobGivenUp is told when the queue gives a job up. For a video that was
// still waiting on its job, the member is told on their page; a video the
// job already refused keeps its own, more exact message.
func (a *App) jobGivenUp(j jobs.Job, _ error) {
	if j.Kind != jobVideo {
		return
	}
	var in videoJob
	if err := j.Decode(&in); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := a.Pool.Exec(ctx,
		`update videos set status = 'failed', error = $2 where file_id = $1 and status = 'processing'`,
		in.FileID, "This video could not be processed. Please try uploading it again."); err != nil {
		a.Log.Error("a failed video could not be marked as failed", "error", err.Error())
	}
}

// deleteVideosOf removes an account's video records, inside the transaction
// that deletes the account. The stored files are removed by storage's own
// hook.
func deleteVideosOf(ctx context.Context, tx pgx.Tx, userID int64) error {
	_, err := tx.Exec(ctx, `delete from videos where owner_id = $1`, userID)
	return err
}

// videoRow is one video in the member's list.
type videoRow struct {
	// FileID is the stored file's public id; it names the video in URLs.
	FileID string
	Title  string
	// Status is processing, ready or failed.
	Status string
	// Error says, for the member, why a failed video failed.
	Error string
	// Length is how long the video runs, as text.
	Length string
	Added  time.Time
	// Poster and Play are signed links, set for a ready video.
	Poster, Play string
}

// videosData is what the videos page shows.
type videosData struct {
	Rows []videoRow
	// Processing reports that some video is still being processed, so the
	// list should keep refreshing itself.
	Processing bool
	// Paused reports that an admin has paused new uploads.
	Paused bool
}

// videos shows the member's videos with a dropzone to add more. The list
// reloads itself when an upload finishes and while a video is processing.
func (a *App) videos(w http.ResponseWriter, r *http.Request) {
	user := auth.CurrentUser(r.Context())
	rows, err := a.Pool.Query(r.Context(),
		`select v.file_id, v.title, v.status, v.error, coalesce(v.duration_ms, 0), v.created_at
		 from videos v join keel.files f on f.public_id = v.file_id
		 where v.owner_id = $1 and f.status <> 'deleting'
		 order by v.created_at desc, v.id desc limit 50`, user.ID)
	if err != nil {
		a.Log.Error("listing videos failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	var data videosData
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (videoRow, error) {
		var v videoRow
		var ms int64
		err := row.Scan(&v.FileID, &v.Title, &v.Status, &v.Error, &ms, &v.Added)
		v.Length = lengthText(time.Duration(ms) * time.Millisecond)
		return v, err
	})
	if err != nil {
		a.Log.Error("listing videos failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	for i := range list {
		v := &list[i]
		switch v.Status {
		case "processing":
			data.Processing = true
		case "ready":
			// Signed links are made here, for this visitor, and last minutes.
			if f, err := a.Files.File(r.Context(), v.FileID); err == nil {
				v.Poster, _ = a.Files.URL(f, storage.URLOptions{Variant: "poster"})
				v.Play, _ = a.Files.URL(f, storage.URLOptions{Variant: "play", TTL: time.Hour})
			}
		}
	}
	data.Rows = list
	// An admin can pause uploads on the panel's settings page.
	data.Paused = a.Settings.Bool(r.Context(), SettingVideosPaused)
	p := a.view(w, r, "Your videos · "+Name, "")
	p.NoIndex = true
	// The page holds signed links, so no cache may keep it.
	w.Header().Set("Cache-Control", "no-store")
	a.show(w, r, p, videosPage(a, data))
}

// deleteVideo removes one of the member's videos and its stored files.
// Someone else's video and one that does not exist get the same answer.
// Storage marks the file for deletion before removing its objects. The
// video disappears from listings even if a later sweep must finish the job.
func (a *App) deleteVideo(w http.ResponseWriter, r *http.Request) {
	user := auth.CurrentUser(r.Context())
	id := chi.URLParam(r, "id")
	var title string
	err := a.Pool.QueryRow(r.Context(), `select title from videos where file_id = $1 and owner_id = $2`, id, user.ID).Scan(&title)
	if errors.Is(err, pgx.ErrNoRows) {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	if err == nil {
		if err = a.Files.Delete(r.Context(), id); errors.Is(err, storage.ErrNotFound) {
			err = nil // never became a stored file, or is gone already
		}
	}
	if err == nil {
		_, err = a.Pool.Exec(r.Context(), `delete from videos where file_id = $1 and owner_id = $2`, id, user.ID)
	}
	if err != nil {
		a.Log.Error("deleting a video failed", "error", err.Error())
		web.Notify(w, r, web.KindError, title+" could not be deleted just now. Please try again.")
		http.Redirect(w, r, "/videos", http.StatusSeeOther)
		return
	}
	web.Notify(w, r, web.KindSuccess, title+" was deleted.")
	http.Redirect(w, r, "/videos", http.StatusSeeOther)
}

// lengthText writes a running time as 1:05 or 1:02:03.
func lengthText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	total := int(d.Round(time.Second).Seconds())
	h, m, sec := total/3600, total%3600/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}
