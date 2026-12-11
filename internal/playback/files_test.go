package playback

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestJoinPlaybackErrorsSurfacesNonNotFoundFirst(t *testing.T) {
	missing := domain.E(domain.KindNotFound, "本地文件不存在", nil)
	unauthorized := domain.E(domain.KindUnauthorized, "115 登录已失效", nil)
	err := joinPlaybackErrors([]error{missing, unauthorized})
	if !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("kind = %v, want unauthorized", domain.KindOf(err))
	}
	if !strings.Contains(err.Error(), "本地文件不存在") || !strings.Contains(err.Error(), "115 登录已失效") {
		t.Fatalf("joined error lost a cause: %v", err)
	}
}

func TestResolveMovieFoldersKeepsDirectFilesWithoutDrive(t *testing.T) {
	service := &Service{}
	direct := &ent.File{FileID: "direct"}
	files, err := service.resolveMovieFolders(context.Background(), 1, []*ent.File{direct})
	if err != nil || len(files) != 1 || files[0] != direct {
		t.Fatalf("files = %+v, error = %v", files, err)
	}
}

func TestPlayableFilesPrefersResumeThenSizeOrder(t *testing.T) {
	larger := &ent.File{FileID: "larger", Size: 10, Path: "a.mp4"}
	smaller := &ent.File{FileID: "smaller", Size: 1, Path: "b.mp4"}
	resume := &domain.WatchResume{FileID: "smaller"}

	files, kept := playableFiles([]*ent.File{smaller, larger}, resume)
	if len(files) != 2 || files[0].FileID != "smaller" || files[1].FileID != "larger" || kept != resume {
		t.Fatalf("files = %+v, resume = %+v", files, kept)
	}

	files, kept = playableFiles([]*ent.File{smaller, larger}, &domain.WatchResume{FileID: "missing"})
	if len(files) != 2 || files[0].FileID != "larger" || files[1].FileID != "smaller" || kept != nil {
		t.Fatalf("missing resume: files = %+v, resume = %+v", files, kept)
	}
}

type stubSourceSession struct {
	download    func(context.Context, string, string) (string, error)
	play        func(context.Context, string, string) ([]pan.PlaySource, error)
	info        func(context.Context, string) (pan.FileInfo, error)
	authVersion uint64
}

func (s stubSourceSession) AuthorizationVersion() uint64 { return s.authVersion }

func (s stubSourceSession) Info(ctx context.Context, fileID string) (pan.FileInfo, error) {
	if s.info != nil {
		return s.info(ctx, fileID)
	}
	return pan.FileInfo{}, nil
}

func (s stubSourceSession) DownloadURL(ctx context.Context, pickCode, userAgent string) (string, error) {
	return s.download(ctx, pickCode, userAgent)
}

func (s stubSourceSession) PlayURL(ctx context.Context, pickCode, userAgent string) ([]pan.PlaySource, error) {
	return s.play(ctx, pickCode, userAgent)
}

func (s stubSourceSession) WithSource(_ context.Context, fn func() error) error { return fn() }

func newTestService(t *testing.T) *Service {
	t.Helper()
	d, err := drive.NewWithClient(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return New(nil, d, time.Minute, nil)
}

func TestResolveSpecsPrefersDirectDownload(t *testing.T) {
	specs, err := newTestService(t).resolveSpecs(context.Background(), stubSourceSession{
		download: func(context.Context, string, string) (string, error) { return "https://cdn.example/video.mp4", nil },
		play: func(context.Context, string, string) ([]pan.PlaySource, error) {
			return nil, errors.New("playback URL must not be requested when a download URL exists")
		},
	}, "acct", "file", "pick", "ua")
	if err != nil || len(specs) != 1 {
		t.Fatalf("specs=%+v err=%v", specs, err)
	}
	if specs[0].mediaType != "video/mp4" || specs[0].address != "https://cdn.example/video.mp4" || specs[0].playlist || specs[0].label != "原画" {
		t.Fatalf("unexpected direct spec: %+v", specs[0])
	}
}

func TestResolveSpecsFallsBackToHLS(t *testing.T) {
	specs, err := newTestService(t).resolveSpecs(context.Background(), stubSourceSession{
		download: func(context.Context, string, string) (string, error) { return "", pan.ErrDownloadUnavailable },
		play: func(context.Context, string, string) ([]pan.PlaySource, error) {
			return []pan.PlaySource{
				{URL: "https://cdn.example/1080.m3u8", Height: 1080, Definition: 1},
				{URL: "https://cdn.example/2160.m3u8", Height: 2160, Definition: 100},
				{URL: "https://cdn.example/720.m3u8", Height: 720, Definition: 100},
				{URL: "https://cdn.example/360.m3u8", Height: 360, Definition: 100},
			}, nil
		},
	}, "acct", "file", "pick", "ua")
	if err != nil || len(specs) != 4 {
		t.Fatalf("specs=%+v err=%v", specs, err)
	}
	for index, want := range []string{"1080p", "2160p", "720p", "360p"} {
		if specs[index].mediaType != "application/x-mpegurl" || !specs[index].playlist || specs[index].label != want {
			t.Fatalf("unexpected spec %d: %+v", index, specs[index])
		}
	}
}

func TestResolveSpecsReportsDownloadErrors(t *testing.T) {
	cause := errors.New("network down")
	if _, err := newTestService(t).resolveSpecs(context.Background(), stubSourceSession{
		download: func(context.Context, string, string) (string, error) { return "", cause },
		play: func(context.Context, string, string) ([]pan.PlaySource, error) {
			return nil, nil
		},
	}, "acct", "file", "pick", "ua"); !errors.Is(err, cause) {
		t.Fatalf("error = %v, want wrapped download failure", err)
	}
}

func TestResolveSpecsReportsTranscodeUnavailable(t *testing.T) {
	_, err := newTestService(t).resolveSpecs(context.Background(), stubSourceSession{
		download: func(context.Context, string, string) (string, error) { return "", pan.ErrDownloadUnavailable },
		play: func(context.Context, string, string) ([]pan.PlaySource, error) {
			return nil, pan.ErrTranscodeUnavailable
		},
	}, "acct", "file", "pick", "ua")
	if !errors.Is(err, drive.ErrTranscodeUnavailable) {
		t.Fatalf("error = %v, want transcode unavailable", err)
	}
}

func TestResolveSpecsCachesDirectURL(t *testing.T) {
	service := newTestService(t)
	downloads := 0
	sess := stubSourceSession{
		download: func(context.Context, string, string) (string, error) {
			downloads++
			return "https://cdn.example/video.mp4?t=4102444800", nil
		},
		play: func(context.Context, string, string) ([]pan.PlaySource, error) {
			return nil, errors.New("playback URL must not be requested when a download URL exists")
		},
	}
	for i := 0; i < 3; i++ {
		specs, err := service.resolveSpecs(context.Background(), sess, "acct", "file", "pick", "ua")
		if err != nil || len(specs) != 1 || specs[0].address != "https://cdn.example/video.mp4?t=4102444800" || specs[0].mediaType != "video/mp4" {
			t.Fatalf("iteration %d: specs=%+v err=%v", i, specs, err)
		}
	}
	if downloads != 1 {
		t.Fatalf("DownloadURL called %d times, want 1 (later calls served from cache)", downloads)
	}
}
