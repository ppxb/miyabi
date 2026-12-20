package actors

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/disintegration/imaging"
	"github.com/ppxb/miyabi/internal/atomicfile"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorimage"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/netx"
	_ "golang.org/x/image/webp" // Register WebP decoding for provider avatars.
)

// imageItem is one actor image to append to a profile gallery.
type imageItem struct {
	url      string
	provider string
	role     string
}

// appendImageRows inserts image items into a profile's images inside the
// caller's transaction, skipping duplicates by provider, URL and role, and
// continuing the position sequence. Inserts are batched. The caller must hold
// persistMu.
func (s *Service) appendImageRows(ctx context.Context, tx *ent.Tx, pid int, items []imageItem) error {
	if len(items) == 0 {
		return nil
	}
	key := func(provider, url, role string) string { return provider + "\x00" + url + "\x00" + role }
	existing, err := tx.ActorImage.Query().Where(actorimage.HasActorWith(actorprofile.ID(pid))).All(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(existing))
	position := 0
	for _, im := range existing {
		seen[key(im.Provider, im.URL, im.Role)] = true
		if im.Position >= position {
			position = im.Position + 1
		}
	}
	builders := make([]*ent.ActorImageCreate, 0, len(items))
	for _, item := range items {
		itemKey := key(item.provider, item.url, item.role)
		if item.url == "" || seen[itemKey] {
			continue
		}
		seen[itemKey] = true
		builders = append(builders, tx.ActorImage.Create().
			SetActorID(pid).SetURL(item.url).SetProvider(item.provider).SetRole(item.role).SetPosition(position))
		position++
	}
	if len(builders) == 0 {
		return nil
	}
	return tx.ActorImage.CreateBulk(builders...).Exec(ctx)
}

// copyProfileImages copies images from one profile to another inside the caller's
// transaction. The caller must hold persistMu.
func (s *Service) copyProfileImages(ctx context.Context, tx *ent.Tx, fromPid, toPid int) error {
	images, err := tx.ActorImage.Query().Where(actorimage.HasActorWith(actorprofile.ID(fromPid))).All(ctx)
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	items := make([]imageItem, 0, len(images))
	for _, im := range images {
		items = append(items, imageItem{url: im.URL, provider: im.Provider, role: im.Role})
	}
	return s.appendImageRows(ctx, tx, toPid, items)
}

// imageRels merges gfriends image paths across the given names. local restricts
// the lookup to the already available index so request paths never download it.
func (s *Service) imageRels(ctx context.Context, names []string, local bool) []string {
	if !s.sourceEnabled(ctx, "gfriends") {
		return nil
	}
	seen := make(map[string]bool)
	var rels []string
	for _, name := range names {
		var images []string
		if local {
			images = s.gfriends.LocalImages(name)
		} else {
			var err error
			if images, err = s.gfriends.Images(ctx, name); err != nil {
				continue
			}
		}
		for _, rel := range images {
			if !seen[rel] {
				seen[rel] = true
				rels = append(rels, rel)
			}
		}
	}
	sort.Strings(rels)
	return rels
}

// profileNames lists the distinct provider spellings linked to a profile.
func (s *Service) profileNames(ctx context.Context, pid int) ([]string, error) {
	names, err := s.db.Actor.Query().
		Where(actor.HasProfileWith(actorprofile.ID(pid)), actor.GenderNEQ(actor.GenderMale)).
		Unique(true).
		Select(actor.FieldName).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, ErrNotFound
	}
	sort.Strings(names)
	return names, nil
}

// FetchImage returns the actor's index-th image bytes (0-based), loaded from the
// local cache when present and otherwise fetched remotely then cached on disk.
func (s *Service) FetchImage(ctx context.Context, pid, index int) ([]byte, error) {
	if index < 0 {
		return nil, ErrNotFound
	}
	sources := s.gallerySources(ctx, pid)
	if index >= len(sources) {
		return nil, ErrNotFound
	}
	return s.loadImage(ctx, sources[index])
}

// placeholderAvatarHashes are known "no image" assets that sources serve as if
// they were photos: gfriends' "Now Printing" PNG, DMM's nowprinting.gif and
// DMM's printing.jpg served by avactress.
var placeholderAvatarHashes = map[string]bool{
	"bfbfca4ddd493082b2dec9919fac67ede1da8483b0c38d617ef3e828ed83bf12": true,
	"fda71b4588a369235dde57cdb4e34023fd30001e97e16f0f5ed6471e99f95811": true,
	"efea457c7fc0fae1eb0ec93f4f719189e38b0679cac47c11b829740d9b5675d8": true,
}

var placeholderAvatarReplacer = strings.NewReplacer("_", "", "-", "", " ", "", "%20", "")

// isPlaceholderAvatarURL reports whether an avatar URL points at a source's
// "no printing" placeholder rather than a portrait.
func isPlaceholderAvatarURL(ref string) bool {
	compact := placeholderAvatarReplacer.Replace(strings.ToLower(ref))
	if strings.Contains(compact, "nowprinting") || strings.Contains(compact, "noprinting") {
		return true
	}
	if i := strings.IndexAny(compact, "?#"); i >= 0 {
		compact = compact[:i]
	}
	segment := compact
	if i := strings.LastIndex(compact, "/"); i >= 0 {
		segment = compact[i+1:]
	}
	switch segment {
	case "printing.jpg", "printing.jpeg", "printing.png", "printing.webp", "printing.gif":
		return true
	}
	return false
}

// isPlaceholderAvatar reports whether an avatar is a known "no image" asset,
// which must count as no avatar so the next source or the text fallback wins.
func isPlaceholderAvatar(src imageSource, data []byte) bool {
	if isPlaceholderAvatarURL(src.ref) {
		return true
	}
	if len(data) == 0 {
		return false
	}
	sum := sha256.Sum256(data)
	return placeholderAvatarHashes[hex.EncodeToString(sum[:])]
}

// FetchAvatar returns the round avatar: a usable gfriends portrait, else an
// explicit provider avatar, else ErrNotFound so the frontend falls back to the
// actor's initial. A positive width returns a resized variant cached beside the
// original. Gallery images are never used as an avatar. Placeholder images
// count as missing.
func (s *Service) FetchAvatar(ctx context.Context, pid, width int) ([]byte, error) {
	names, err := s.profileNames(ctx, pid)
	if err != nil {
		return nil, err
	}
	if s.sourceEnabled(ctx, "gfriends") {
		for _, src := range s.avatarSources(ctx, pid, names) {
			if isPlaceholderAvatarURL(src.ref) {
				continue
			}
			if data, ok := s.cachedAvatarVariant(src, width); ok {
				return data, nil
			}
			data, err := s.loadImage(ctx, src)
			if err == nil && !isPlaceholderAvatar(src, data) {
				return s.saveAvatarVariant(ctx, src, width, data), nil
			}
			if err != nil {
				slog.WarnContext(ctx, "load gfriends actor avatar failed", "profile", pid, "error", err)
			}
		}
	}
	// Only an explicit provider avatar may follow gfriends. Gallery pictures
	// and the avatar scraped with the movies are not avatars.
	var providers []string
	for _, provider := range s.providers {
		if s.sourceEnabled(ctx, provider.Name()) {
			providers = append(providers, provider.Name())
		}
	}
	if len(providers) == 0 {
		return nil, ErrNotFound
	}
	photos, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderIn(providers...), actorimage.RoleEQ("avatar")).
		Select(actorimage.FieldProvider, actorimage.FieldURL).
		Order(ent.Asc(actorimage.FieldPosition)).All(ctx)
	if err != nil {
		return nil, err
	}
	byProvider := make(map[string][]*ent.ActorImage)
	for _, photo := range photos {
		byProvider[photo.Provider] = append(byProvider[photo.Provider], photo)
	}
	for _, name := range providers {
		for _, photo := range byProvider[name] {
			src := imageSource{provider: photo.Provider, ref: photo.URL}
			if isPlaceholderAvatarURL(src.ref) {
				continue
			}
			if data, ok := s.cachedAvatarVariant(src, width); ok {
				return data, nil
			}
			data, err := s.loadImage(ctx, src)
			if err == nil && !isPlaceholderAvatar(src, data) {
				return s.saveAvatarVariant(ctx, src, width, data), nil
			}
			if err != nil {
				slog.WarnContext(ctx, "load provider actor avatar failed", "profile", pid, "provider", name, "error", err)
			}
		}
	}
	return nil, ErrNotFound
}

const (
	avatarVariantVersion = "v1"
	// Media-server clients render actor photos larger than the web avatar.
	mediaServerAvatarWidth = 256
)

// cachedAvatarVariant returns a previously resized avatar. Variants live beside
// the original actor image cache and are keyed by source and width.
func (s *Service) cachedAvatarVariant(src imageSource, width int) ([]byte, bool) {
	if width <= 0 || s.dataDir == "" {
		return nil, false
	}
	data, err := os.ReadFile(s.avatarVariantPath(src, width))
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// saveAvatarVariant resizes and caches the avatar, returning the original bytes
// when the source cannot be decoded.
func (s *Service) saveAvatarVariant(ctx context.Context, src imageSource, width int, data []byte) []byte {
	if width <= 0 {
		return data
	}
	variant, err := resizeAvatar(data, width)
	if err != nil {
		slog.WarnContext(ctx, "resize actor avatar failed", "width", width, "error", err)
		variant = data
	}
	if s.dataDir != "" {
		path := s.avatarVariantPath(src, width)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			_ = atomicfile.WriteFile(path, variant, 0o644)
		}
	}
	return variant
}

func (s *Service) avatarVariantPath(src imageSource, width int) string {
	sum := sha1.Sum([]byte(src.provider + "|" + src.ref))
	name := fmt.Sprintf("%s-w%d-%s.jpg", hex.EncodeToString(sum[:]), width, avatarVariantVersion)
	return filepath.Join(s.dataDir, "actors", name)
}

func resizeAvatar(data []byte, width int) ([]byte, error) {
	source, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, err
	}
	if source.Bounds().Dx() <= width {
		return data, nil
	}
	if !isOpaque(source) {
		background := imaging.New(source.Bounds().Dx(), source.Bounds().Dy(), color.White)
		source = imaging.Overlay(background, source, stdimage.Point{}, 1)
	}
	resized := imaging.Resize(source, width, 0, imaging.Lanczos)
	var buffer bytes.Buffer
	if err := imaging.Encode(&buffer, resized, imaging.JPEG, imaging.JPEGQuality(85)); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func isOpaque(img stdimage.Image) bool {
	opaque, ok := img.(interface{ Opaque() bool })
	return ok && opaque.Opaque()
}

// Avatar resolves the avatar the app shows for a profile, for callers such as
// the Emby sync that need the bytes instead of the HTTP endpoint. It reuses the
// 256px variant cache so media servers do not store the original image.
func (s *Service) Avatar(ctx context.Context, pid int) (domain.Media, bool, error) {
	data, err := s.FetchAvatar(ctx, pid, mediaServerAvatarWidth)
	if errors.Is(err, ErrNotFound) {
		return domain.Media{}, false, nil
	}
	if err != nil {
		return domain.Media{}, false, err
	}
	return domain.Media{ContentType: http.DetectContentType(data), Body: data}, true, nil
}

type imageSource struct {
	provider string
	ref      string
}

// gallerySources lists the persisted enrichment gallery. gfriends portraits and
// provider avatars are deliberately excluded: the gallery aggregates enrichment
// sources only.
func (s *Service) gallerySources(ctx context.Context, pid int) []imageSource {
	images, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.RoleEQ("gallery")).
		Order(ent.Asc(actorimage.FieldPosition)).
		All(ctx)
	if err != nil {
		return nil
	}
	out := make([]imageSource, 0, len(images))
	for _, im := range images {
		if isRetiredActorSource(im.Provider, im.URL) {
			continue
		}
		out = append(out, imageSource{provider: im.Provider, ref: im.URL})
	}
	return out
}

// avatarSources lists gfriends portraits: persisted rows first, or a live index
// lookup while the enrichment worker has not stored them yet.
func (s *Service) avatarSources(ctx context.Context, pid int, names []string) []imageSource {
	images, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Order(ent.Asc(actorimage.FieldPosition)).
		All(ctx)
	if err == nil && len(images) > 0 {
		out := make([]imageSource, 0, len(images))
		for _, im := range images {
			out = append(out, imageSource{provider: im.Provider, ref: im.URL})
		}
		return out
	}
	rels := s.imageRels(ctx, names, true)
	out := make([]imageSource, 0, len(rels))
	for _, rel := range rels {
		out = append(out, imageSource{provider: "gfriends", ref: rel})
	}
	return out
}

func (s *Service) loadImage(ctx context.Context, src imageSource) ([]byte, error) {
	if s.dataDir == "" {
		return s.fetchImageBytes(ctx, src)
	}
	sum := sha1.Sum([]byte(src.provider + "|" + src.ref))
	path := filepath.Join(s.dataDir, "actors", hex.EncodeToString(sum[:]))
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		return data, nil
	}
	data, err := s.fetchImageBytes(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = atomicfile.WriteFile(path, data, 0o644)
	}
	return data, nil
}

const maxImageBytes = 10 << 20

func (s *Service) fetchImageBytes(ctx context.Context, src imageSource) ([]byte, error) {
	if src.provider == "gfriends" {
		return s.gfriends.FetchRel(ctx, src.ref)
	}
	if s.imageHTTP == nil {
		return nil, errors.New("actor image http client not configured")
	}
	request := netx.Request{Method: http.MethodGet, URL: src.ref}
	response, err := s.imageHTTP.Do(ctx, request, netx.Call{
		MaxBody: maxImageBytes,
		Status: func(response *netx.Response) error {
			if response.StatusCode != http.StatusOK {
				return fmt.Errorf("actor image status %d %s", response.StatusCode, http.StatusText(response.StatusCode))
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if ct := response.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "image/") {
		return nil, errors.New("actor image content-type " + ct)
	}
	return response.Body, nil
}

// seedGfriendsImages stores the actor's gfriends portraits once. The cheap row
// count runs before the per-name gfriends index lookups, so a profile that
// already has portraits skips them; persistImages repeats the count under
// persistMu to keep the check atomic with the insert.
func (s *Service) seedGfriendsImages(ctx context.Context, pid int, names []string) error {
	count, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Count(ctx)
	if err != nil || count > 0 {
		return err
	}
	return s.persistImages(ctx, pid, s.imageRels(ctx, names, false))
}

// persistImages seeds the actor's gfriends portraits once, only while the
// profile has no gfriends rows. Existing provider gallery images must not block
// the portrait from being stored. rels is already deduplicated by imageRels,
// and a single bulk insert is atomic.
func (s *Service) persistImages(ctx context.Context, pid int, rels []string) error {
	if len(rels) == 0 {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	count, err := s.db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(pid)), actorimage.ProviderEQ("gfriends")).
		Count(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	builders := make([]*ent.ActorImageCreate, 0, len(rels))
	for position, rel := range rels {
		builders = append(builders, s.db.ActorImage.Create().
			SetActorID(pid).SetURL(rel).SetProvider("gfriends").SetRole("portrait").SetPosition(position))
	}
	return s.db.ActorImage.CreateBulk(builders...).Exec(ctx)
}
