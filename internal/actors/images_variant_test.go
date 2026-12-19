package actors

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

func actorTestImageClient(httpClient *http.Client) *netx.Client {
	return netx.NewStdWithHTTP(httpClient, netx.Config{Source: "actors", MaxBody: 10 << 20})
}

func testAvatarJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestResizeAvatarDownscalesAndKeepsSmallImages(t *testing.T) {
	large := testAvatarJPEG(t, 400, 200)
	resized, err := resizeAvatar(large, 128)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(resized))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 128 || decoded.Bounds().Dy() != 64 {
		t.Fatalf("resized bounds = %v", decoded.Bounds())
	}

	small := testAvatarJPEG(t, 100, 50)
	unchanged, err := resizeAvatar(small, 128)
	if err != nil || !bytes.Equal(unchanged, small) {
		t.Fatalf("small avatar was re-encoded: err=%v", err)
	}
}

func TestFetchAvatarCachesVariantBesideActorImages(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	dir := t.TempDir()
	imageBytes := testAvatarJPEG(t, 400, 200)
	var fetched atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !fetched.CompareAndSwap(false, true) {
			http.Error(w, "unexpected avatar refetch", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(server.Close)

	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-005").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	avatarURL := server.URL + "/avatar.jpg"
	db.ActorImage.Create().SetActorID(pid).SetURL(avatarURL).
		SetProvider("avactress").SetRole("avatar").SetPosition(0).SaveX(ctx)

	svc := New(db, nil, dir, actorTestImageClient(server.Client()), &fixedProvider{name: "avactress"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}

	data, err := svc.FetchAvatar(ctx, pid, 128)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 128 {
		t.Fatalf("variant width = %d", decoded.Bounds().Dx())
	}
	media, found, err := svc.Avatar(ctx, pid)
	if err != nil || !found || media.ContentType != "image/jpeg" {
		t.Fatalf("media server avatar = %+v, found=%v, err=%v", media, found, err)
	}
	serverImage, err := jpeg.Decode(bytes.NewReader(media.Body))
	if err != nil {
		t.Fatal(err)
	}
	if serverImage.Bounds().Dx() != 256 {
		t.Fatalf("media server avatar width = %d", serverImage.Bounds().Dx())
	}
	serverAvatar := media.Body

	sum := sha1.Sum([]byte("avactress|" + avatarURL))
	raw := filepath.Join(dir, "actors", hex.EncodeToString(sum[:]))
	if err := os.Remove(raw); err != nil {
		t.Fatalf("remove raw avatar cache: %v", err)
	}

	// Cached variants must be served without touching the raw cache or network.
	cached, err := svc.FetchAvatar(ctx, pid, 128)
	if err != nil || !bytes.Equal(cached, data) {
		t.Fatalf("cached variant = %d bytes, err = %v", len(cached), err)
	}
	cachedMedia, found, err := svc.Avatar(ctx, pid)
	if err != nil || !found || !bytes.Equal(cachedMedia.Body, serverAvatar) {
		t.Fatalf("cached media server avatar: found=%v err=%v", found, err)
	}
	variants, err := filepath.Glob(filepath.Join(dir, "actors", "*-w*-v1.jpg"))
	if err != nil || len(variants) != 2 {
		t.Fatalf("variant files = %v, err = %v", variants, err)
	}
}
