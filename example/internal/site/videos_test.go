package site_test

import (
	"bytes"
	"context"
	"html"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/media"
	"github.com/freddiehdxd/keel/storage"

	"github.com/freddiehdxd/keel-starter/internal/site"
	"github.com/freddiehdxd/keel-starter/migrations"
)

// sampleVideo makes a two-second MP4 with ffmpeg, or skips the test when
// ffmpeg is not installed (fails when KEEL_TEST_REQUIRE lists ffmpeg).
func sampleVideo(t *testing.T) []byte {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		if keeltest.Required("ffmpeg") {
			t.Fatal("KEEL_TEST_REQUIRE lists ffmpeg but it is not on PATH")
		}
		t.Skip("ffmpeg is not installed; the video job is tested only where it is")
	}
	out := filepath.Join(t.TempDir(), "sample.mp4")
	msg, err := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=15",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-y", out).CombinedOutput()
	if err != nil {
		t.Fatalf("making the sample video: %v\n%s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// runJobs makes every waiting job due and runs them all.
func runJobs(t *testing.T, app *site.App) {
	t.Helper()
	ctx := context.Background()
	if _, err := app.Pool.Exec(ctx, `update keel.jobs set run_at = now() - interval '1 minute' where status = 'queued'`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Jobs.Drain(ctx); err != nil {
		t.Fatal(err)
	}
}

// videoStatus reads a video's status and error by its file id.
func videoStatus(t *testing.T, app *site.App, fileID string) (status, problem string) {
	t.Helper()
	if err := app.Pool.QueryRow(context.Background(), `select status, error from videos where file_id = $1`, fileID).Scan(&status, &problem); err != nil {
		t.Fatalf("reading the video: %v", err)
	}
	return status, problem
}

func TestVideoDurationFollowsOwnersCurrentPlan(t *testing.T) {
	data := sampleVideo(t) // two seconds
	app, h := newApp(t)
	app.VideoMax = 1500 * time.Millisecond
	free, _ := login(t, app, "free@example.com")
	pro, owner := login(t, app, "pro@example.com")
	if err := app.Pay.Grant(t.Context(), owner, site.PlanPro, time.Time{}); err != nil {
		t.Fatal(err)
	}
	freeID := upload(t, h, free, site.KindVideo, "free.mp4", data)
	proID := upload(t, h, pro, site.KindVideo, "pro.mp4", data)
	runJobs(t, app)
	if status, problem := videoStatus(t, app, freeID); status != "failed" || !strings.Contains(problem, "at most") {
		t.Fatalf("free: %s (%s)", status, problem)
	}
	if status, problem := videoStatus(t, app, proID); status != "ready" {
		t.Fatalf("Pro: %s (%s)", status, problem)
	}
	// The Pro limit is still enforced. Scale it down to avoid manufacturing
	// an hour of footage in a test.
	app.VideoMax = 750 * time.Millisecond
	longID := upload(t, h, pro, site.KindVideo, "long.mp4", data)
	runJobs(t, app)
	if status, problem := videoStatus(t, app, longID); status != "failed" || !strings.Contains(problem, "1.5s") {
		t.Fatalf("over Pro limit: %s (%s)", status, problem)
	}
}

func TestVideoMigrationPreservesLinkedVideos(t *testing.T) {
	// Start with the released schema, including an orphan left by the
	// former admin action. The upgrade must keep the other video.
	ctx := t.Context()
	old := fstest.MapFS{}
	for _, name := range []string{"0001_greetings.sql", "0002_videos.sql"} {
		data, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: data}
	}
	pool := keeltest.NewDB(t, auth.Migrations, storage.Migrations, db.Source{Name: "site", FS: old})
	if _, err := pool.Exec(ctx, `
		insert into keel.files (public_id, owner_id, kind, status, object_key, name, content_type, size, part_size, resume_hash, created_at)
		values ('kept', 1, 'video', 'ready', 'clip', 'clip.mp4', 'video/mp4', 100, 100, 'hash', now());
		insert into videos (owner_id, file_id, title) values (1, 'kept', 'Clip'), (1, 'missing', 'Removed')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, pool, db.Source{Name: "site", FS: migrations.FS}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	if err := pool.QueryRow(ctx, "select array_agg(file_id) from videos").Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "kept" {
		t.Fatalf("videos after upgrade: %v", ids)
	}
}

func TestRemovingAnAdminUploadAlsoRemovesItsVideo(t *testing.T) {
	app, h := newApp(t)
	member, _ := login(t, app, "member@example.com")
	boss := adminLogin(t, app, "boss@example.com")
	video := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	id := upload(t, h, member, site.KindVideo, "removed-clip.mp4", video)
	if _, err := app.Pool.Exec(t.Context(), "update videos set status = 'ready' where file_id = $1", id); err != nil {
		t.Fatal(err)
	}
	if rec := form(h, "/admin/uploads/"+id+"/actions/remove", boss, ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("remove upload: status %d", rec.Code)
	}
	runJobs(t, app) // A pending processing job must leave the removed video alone.
	var videos, files int
	if err := app.Pool.QueryRow(t.Context(), `select (select count(*) from videos where file_id = $1),
		(select count(*) from keel.files where public_id = $1)`, id).Scan(&videos, &files); err != nil {
		t.Fatal(err)
	}
	if videos != 0 || files != 0 {
		t.Fatalf("after removal: %d videos, %d files", videos, files)
	}
	if rec := send(h, "GET", "/videos", member, "", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "removed-clip") {
		t.Fatal("member's video list did not reflect removal")
	}
}

func TestAVideoIsProcessedEndToEnd(t *testing.T) {
	data := sampleVideo(t)
	app, h := newApp(t)
	cookie, _ := login(t, app, "filmer@example.com")

	id := upload(t, h, cookie, site.KindVideo, "Holiday clip.mp4", data)

	// At once it is listed as processing, and the list keeps refreshing.
	page := send(h, "GET", "/videos", cookie, "", nil).Body.String()
	for _, want := range []string{"Holiday clip", "Processing", `hx-trigger="keel:uploaded from:body, every 3s"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page while processing lacks %q", want)
		}
	}
	if strings.Contains(page, `type="video/mp4"`) {
		t.Error("a video that is not ready has a player")
	}

	runJobs(t, app)
	if status, problem := videoStatus(t, app, id); status != "ready" {
		t.Fatalf("after the job the video is %s (%s)", status, problem)
	}

	page = send(h, "GET", "/videos", cookie, "", nil).Body.String()
	if strings.Contains(page, "every 3s") {
		t.Error("the list still refreshes itself with nothing left to process")
	}
	poster := regexp.MustCompile(`poster="([^"]+)"`).FindStringSubmatch(page)
	play := regexp.MustCompile(`<source src="([^"]+)" type="video/mp4"`).FindStringSubmatch(page)
	if poster == nil || play == nil {
		t.Fatalf("the ready video has no player with a poster:\n%s", page)
	}
	if !strings.Contains(page, "0:02") {
		t.Error("the running time is not shown")
	}
	// The poster is a JPEG and the copy is an MP4 with its index in front.
	rec := send(h, "GET", html.UnescapeString(poster[1]), "", "", nil)
	if rec.Code != 200 || !bytes.HasPrefix(rec.Body.Bytes(), []byte{0xff, 0xd8}) || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("poster: status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = send(h, "GET", html.UnescapeString(play[1]), "", "", nil)
	body := rec.Body.Bytes()
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "video/mp4" || !bytes.Contains(body[:min(len(body), 64)], []byte("ftyp")) {
		t.Errorf("playable copy: status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if moov, mdat := bytes.Index(body, []byte("moov")), bytes.Index(body, []byte("mdat")); moov < 0 || moov > mdat {
		t.Error("the playable copy's index is not at the front")
	}

	// Running the job again changes nothing that matters.
	if _, err := app.Jobs.Enqueue(context.Background(), "video.process", map[string]string{"file_id": id}); err != nil {
		t.Fatal(err)
	}
	runJobs(t, app)
	if status, _ := videoStatus(t, app, id); status != "ready" {
		t.Fatalf("after a second run the video is %s", status)
	}

	// Someone else cannot delete it, and cannot tell that it exists.
	other, _ := login(t, app, "other@example.com")
	if rec := send(h, "POST", "/videos/"+id+"/delete", other, "application/x-www-form-urlencoded", nil); rec.Code != http.StatusNotFound {
		t.Errorf("another account deleting the video: status %d", rec.Code)
	}
	// Its owner can; the record and the stored files go.
	if rec := send(h, "POST", "/videos/"+id+"/delete", cookie, "application/x-www-form-urlencoded", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("deleting: status %d", rec.Code)
	}
	var videos, files int
	app.Pool.QueryRow(context.Background(), `select (select count(*) from videos), (select count(*) from keel.files)`).Scan(&videos, &files)
	if videos != 0 || files != 0 {
		t.Errorf("after deleting: %d video(s), %d stored file(s)", videos, files)
	}
}

func TestAFileThatOnlyLooksLikeAVideoIsRefusedByTheJob(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	app, h := newApp(t)
	cookie, _ := login(t, app, "filmer@example.com")
	// A real MP4 header followed by nothing a player could use.
	fake := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	id := upload(t, h, cookie, site.KindVideo, "fake.mp4", fake)
	runJobs(t, app)
	status, problem := videoStatus(t, app, id)
	if status != "failed" || !strings.Contains(problem, "could not be read as a video") {
		t.Fatalf("status %s, message %q", status, problem)
	}
	page := send(h, "GET", "/videos", cookie, "", nil).Body.String()
	if !strings.Contains(page, "could not be read as a video") || !strings.Contains(page, "Failed") {
		t.Error("the member is not told why the video failed")
	}
	// It is not tried again.
	var jobStatus string
	app.Pool.QueryRow(context.Background(), `select status from keel.jobs where kind = 'video.process'`).Scan(&jobStatus)
	if jobStatus != "failed" {
		t.Errorf("the job is %s; want failed, with no more tries", jobStatus)
	}
}

func TestWithoutFFmpegTheMemberAndTheOperatorAreTold(t *testing.T) {
	app, h := newAppWith(t, func(p *site.Parts) {
		p.Media = media.Options{FFmpeg: filepath.Join(t.TempDir(), "not-installed")}
	})
	cookie, _ := login(t, app, "filmer@example.com")
	video := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	id := upload(t, h, cookie, site.KindVideo, "clip.mp4", video)
	runJobs(t, app)

	status, problem := videoStatus(t, app, id)
	if status != "failed" || !strings.Contains(problem, "not set up") {
		t.Fatalf("status %s, message %q", status, problem)
	}
	// The operator's record says how to fix it; the member's page does not
	// show install commands.
	var reason string
	app.Pool.QueryRow(context.Background(), `select last_error from keel.jobs where kind = 'video.process'`).Scan(&reason)
	if !strings.Contains(reason, "apt install ffmpeg") {
		t.Errorf("the job's reason does not say how to install ffmpeg: %q", reason)
	}
	if page := send(h, "GET", "/videos", cookie, "", nil).Body.String(); strings.Contains(page, "apt install") {
		t.Error("install commands are shown to the member")
	}
}

func TestDeletingAnAccountRemovesItsVideos(t *testing.T) {
	app, h := newApp(t)
	cookie, _ := login(t, app, "leaver@example.com")
	video := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	upload(t, h, cookie, site.KindVideo, "clip.mp4", video)

	token := strings.TrimPrefix(cookie, app.Auth.SessionCookieName()+"=")
	if err := app.Auth.DeleteAccount(context.Background(), token, auth.Meta{IP: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	var videos int
	app.Pool.QueryRow(context.Background(), `select count(*) from videos`).Scan(&videos)
	if videos != 0 {
		t.Fatalf("%d video record(s) left after the account was deleted", videos)
	}
	// The job that was waiting finds nothing to do and ends quietly.
	runJobs(t, app)
	var failed int
	app.Pool.QueryRow(context.Background(), `select count(*) from keel.jobs where status = 'failed'`).Scan(&failed)
	if failed != 0 {
		t.Errorf("%d job(s) failed after the account was deleted", failed)
	}
}

func TestMailGoesThroughTheJobQueue(t *testing.T) {
	var sent []string
	app, h := newAppWith(t, func(p *site.Parts) { p.Sender = recordMail{&sent} })
	form := "email=newcomer%40example.com"
	if rec := send(h, "POST", "/signup", "", "application/x-www-form-urlencoded", []byte(form)); rec.Code >= 400 {
		t.Fatalf("signing up: status %d", rec.Code)
	}
	if len(sent) != 0 {
		t.Fatal("the email was sent during the request")
	}
	runJobs(t, app)
	if len(sent) != 1 || sent[0] != "newcomer@example.com" {
		t.Fatalf("sent after the jobs ran: %v", sent)
	}
	entries, total, err := app.Mail.Log(context.Background(), "sent", "", 10, 0)
	if err != nil || total != 1 || entries[0].To != "newcomer@example.com" {
		t.Fatalf("mail log: %+v, %v", entries, err)
	}
}

func TestALongNameInAnyAlphabetIsFine(t *testing.T) {
	app, h := newApp(t)
	cookie, _ := login(t, app, "filmer@example.com")
	video := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	// 121 bytes: a cut at 120 bytes would land inside the last character.
	name := "a" + strings.Repeat("\u6f22", 40) + ".mp4"
	id := upload(t, h, cookie, site.KindVideo, name, video)
	var title string
	if err := app.Pool.QueryRow(context.Background(), `select title from videos where file_id = $1`, id).Scan(&title); err != nil {
		t.Fatalf("the video was not recorded: %v", err)
	}
	if !strings.HasPrefix(title, "a\u6f22") {
		t.Errorf("title = %q", title)
	}
}

func TestAVideoThatHidesItsLengthIsStillHeldToTheLimit(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	// A WebM written to a pipe, the way a browser records one: it states
	// no length at all.
	var out bytes.Buffer
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=4:size=320x240:rate=15",
		"-c:v", "libvpx", "-b:v", "200k", "-f", "webm", "pipe:1")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("making the sample: %v", err)
	}
	app, h := newApp(t)
	app.VideoMax = 2 * time.Second
	cookie, _ := login(t, app, "filmer@example.com")
	id := upload(t, h, cookie, site.KindVideo, "stream.webm", out.Bytes())
	runJobs(t, app)
	status, problem := videoStatus(t, app, id)
	if status != "failed" || !strings.Contains(problem, "at most") {
		t.Fatalf("a four-second video with a two-second limit is %s (%q)", status, problem)
	}
}
