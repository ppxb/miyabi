package drive

import (
	"context"
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/pan"
)

type playableSessionStub struct {
	Session
	info    pan.FileInfo
	infoErr error
	calls   int
}

func (s *playableSessionStub) Info(context.Context, string) (pan.FileInfo, error) {
	s.calls++
	return s.info, s.infoErr
}

func TestOpenPlayableUsesRecordPickCodeWithoutProviderLookup(t *testing.T) {
	sess := &playableSessionStub{infoErr: errors.New("info must not be called")}
	source := domain.LibrarySource{AccountID: "a", Directory: domain.LibraryDirectory{ID: "root"}}
	record := &ent.File{FileID: "video", Name: "ABP-001.mp4", PickCode: "pick"}

	playable, err := OpenPlayable(context.Background(), sess, source, record)
	if err != nil {
		t.Fatal(err)
	}
	want := PlayableFile{FileID: "video", PickCode: "pick", Name: "ABP-001.mp4"}
	if playable != want || sess.calls != 0 {
		t.Fatalf("playable = %+v calls=%d, want %+v calls=0", playable, sess.calls, want)
	}
}

func TestOpenPlayableReadsMissingPickCodeFromProvider(t *testing.T) {
	source := domain.LibrarySource{AccountID: "a", Directory: domain.LibraryDirectory{ID: "root"}}
	record := &ent.File{FileID: "video", Name: "legacy.mp4"}

	cases := []struct {
		name string
		info pan.FileInfo
		want PlayableFile
		kind domain.Kind
	}{
		{
			name: "fills pick code and name",
			info: pan.FileInfo{
				File: pan.File{ID: "video", Name: "ABP-001.mp4", PickCode: "pick"},
				Path: []pan.Directory{{ID: "root"}},
			},
			want: PlayableFile{FileID: "video", PickCode: "pick", Name: "ABP-001.mp4"},
		},
		{
			name: "rejects directory",
			info: pan.FileInfo{
				File: pan.File{ID: "video", Name: "ABP-001.mp4", PickCode: "pick", IsDirectory: true},
				Path: []pan.Directory{{ID: "root"}},
			},
			kind: domain.KindNotFound,
		},
		{
			name: "rejects non video",
			info: pan.FileInfo{
				File: pan.File{ID: "video", Name: "notes.txt", PickCode: "pick"},
				Path: []pan.Directory{{ID: "root"}},
			},
			kind: domain.KindNotFound,
		},
		{
			name: "rejects file outside source",
			info: pan.FileInfo{
				File: pan.File{ID: "video", Name: "ABP-001.mp4", PickCode: "pick"},
				Path: []pan.Directory{{ID: "other"}},
			},
			kind: domain.KindNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := &playableSessionStub{info: tc.info}
			playable, err := OpenPlayable(context.Background(), sess, source, record)
			if tc.kind != 0 {
				if !domain.IsKind(err, tc.kind) {
					t.Fatalf("error = %v, want kind %v", err, tc.kind)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if playable != tc.want || sess.calls != 1 {
				t.Fatalf("playable = %+v calls=%d, want %+v calls=1", playable, sess.calls, tc.want)
			}
		})
	}
}

func TestOpenPlayableRejectsInvalidRecords(t *testing.T) {
	source := domain.LibrarySource{AccountID: "a", Directory: domain.LibraryDirectory{ID: "root"}}
	if _, err := OpenPlayable(context.Background(), &playableSessionStub{}, source, &ent.File{FileID: "v", Name: "notes.txt", PickCode: "pick"}); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("non-video error = %v, want KindNotFound", err)
	}
	if _, err := OpenPlayable(context.Background(), &playableSessionStub{
		info: pan.FileInfo{File: pan.File{ID: "v", Name: "ABP-001.mp4"}, Path: []pan.Directory{{ID: "root"}}},
	}, source, &ent.File{FileID: "v", Name: "legacy.mp4"}); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing pick code error = %v, want KindNotFound", err)
	}
}
