package embycompat

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/library"
	"github.com/ppxb/miyabi/internal/playback"
)

const (
	settingsSettingKey = "emby.compat"
	serverIDSettingKey = "emby.server_id"
	tokenIssuer        = "miyabi-emby"
	embyTokenTTL       = 365 * 24 * time.Hour
	passwordIterations = 120_000
)

// Library supplies the visible movie library and its movie details.
type Library interface {
	BrowseMovies(context.Context, library.BrowseFilter) (library.Page, error)
	Movie(context.Context, int) (library.MovieDetail, error)
	FileScope(context.Context) (predicate.File, error)
}

// Playback supplies file resolution and watch history synchronisation.
type Playback interface {
	PrimaryFile(context.Context, int) (playback.PrimaryFile, error)
	SaveProgress(context.Context, int, string, float64, float64, *domain.PlaybackSettings, ...domain.PlaybackProgressVersion) error
	DeleteHistory(context.Context, int) (int, error)
}

// Artwork reads locally cached artwork bytes by its stored /api/library/artwork URL.
type Artwork interface {
	ReadURL(string) ([]byte, error)
}

// Actors supplies canonical actor profiles and avatar bytes.
type Actors interface {
	Detail(context.Context, int) (actors.Detail, error)
	Avatar(context.Context, int) (domain.Media, bool, error)
}

var ErrInvalidCredentials = domain.E(domain.KindUnauthorized, "用户名或密码错误", nil)

// storedSettings is the persisted configuration row for the built-in server.
type storedSettings struct {
	Enabled      bool   `json:"enabled"`
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash,omitempty"`
	TokenSecret  string `json:"token_secret,omitempty"`
}

type Service struct {
	db       *ent.Client
	library  Library
	playback Playback
	artwork  Artwork
	actors   Actors
	serverID string

	mu           sync.RWMutex
	enabled      bool
	username     string
	passwordHash string
	randomSecret []byte
	tokenSecret  []byte
	secretBase   []byte
}

// New builds the Emby compatibility service and loads its saved settings.
// secretBase is mixed into token signing so leaking the database alone does not
// reveal the Emby token signing key when the access password is configured.
func New(ctx context.Context, db *ent.Client, librarySvc Library, play Playback, artwork Artwork, actorsSvc Actors, secretBase string) (*Service, error) {
	stored, found, err := database.LoadSetting[storedSettings](ctx, db, settingsSettingKey)
	if err != nil {
		return nil, err
	}
	if !found {
		stored = storedSettings{Username: DefaultUsername}
	}
	stored.Username = strings.TrimSpace(stored.Username)
	if stored.Username == "" {
		stored.Username = DefaultUsername
	}
	serverID, serverFound, err := database.LoadSetting[string](ctx, db, serverIDSettingKey)
	if err != nil {
		return nil, err
	}
	if !serverFound || strings.TrimSpace(serverID) == "" {
		serverID = uuid.NewString()
		if err := database.SaveSetting(ctx, db, serverIDSettingKey, serverID); err != nil {
			return nil, err
		}
	}
	randomSecret, err := hex.DecodeString(stored.TokenSecret)
	if err != nil || len(randomSecret) < 16 {
		randomSecret, err = newTokenSecret()
		if err != nil {
			return nil, err
		}
		stored.TokenSecret = hex.EncodeToString(randomSecret)
		if err := database.SaveSetting(ctx, db, settingsSettingKey, stored); err != nil {
			return nil, err
		}
	}
	base := []byte(secretBase)
	return &Service{
		db:           db,
		library:      librarySvc,
		playback:     play,
		artwork:      artwork,
		actors:       actorsSvc,
		serverID:     serverID,
		enabled:      stored.Enabled,
		username:     stored.Username,
		passwordHash: stored.PasswordHash,
		randomSecret: randomSecret,
		tokenSecret:  combineTokenSecret(base, randomSecret),
		secretBase:   base,
	}, nil
}

func combineTokenSecret(base, random []byte) []byte {
	mac := hmac.New(sha256.New, base)
	_, _ = mac.Write(random)
	return mac.Sum(nil)
}

func newTokenSecret() ([]byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate emby token secret: %w", err)
	}
	return raw, nil
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate emby password salt: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, passwordIterations, 32)
	if err != nil {
		return "", fmt.Errorf("hash emby password: %w", err)
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s",
		passwordIterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 || iterations > 10_000_000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// Settings returns the user-editable configuration without the password.
func (s *Service) Settings() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Settings{
		Enabled:     s.enabled,
		Username:    s.username,
		HasPassword: s.passwordHash != "",
	}
}

// UpdateSettings validates and persists the built-in server configuration.
// An empty password keeps the currently saved password; disabling keeps the
// saved username so another tab cannot overwrite a newer value.
func (s *Service) UpdateSettings(ctx context.Context, update SettingsUpdate) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	username := strings.TrimSpace(update.Username)
	if username == "" {
		if update.Enabled {
			return Settings{}, domain.E(domain.KindInvalid, "请填写用户名", nil)
		}
		username = s.username
	}
	hash := s.passwordHash
	randomSecret := s.randomSecret
	rotate := update.Enabled != s.enabled
	if strings.TrimSpace(update.Password) != "" {
		next, err := hashPassword(update.Password)
		if err != nil {
			return Settings{}, err
		}
		hash = next
		rotate = true
	}
	if update.Enabled && hash == "" {
		return Settings{}, domain.E(domain.KindInvalid, "请设置登录密码", nil)
	}
	if rotate {
		next, err := newTokenSecret()
		if err != nil {
			return Settings{}, err
		}
		randomSecret = next
	}
	stored := storedSettings{
		Enabled:      update.Enabled,
		Username:     username,
		PasswordHash: hash,
		TokenSecret:  hex.EncodeToString(randomSecret),
	}
	if err := database.SaveSetting(ctx, s.db, settingsSettingKey, stored); err != nil {
		return Settings{}, err
	}
	s.enabled = update.Enabled
	s.username = username
	s.passwordHash = hash
	s.randomSecret = randomSecret
	s.tokenSecret = combineTokenSecret(s.secretBase, randomSecret)
	return Settings{
		Enabled:     s.enabled,
		Username:    s.username,
		HasPassword: s.passwordHash != "",
	}, nil
}

func (s *Service) Enabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.enabled
}

func (s *Service) Username() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.username
}

func (s *Service) ServerID() string { return s.serverID }

func (s *Service) PublicUser() User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return User{
		Name:                  s.username,
		ServerId:              s.serverID,
		Id:                    userID,
		HasPassword:           s.passwordHash != "",
		HasConfiguredPassword: s.passwordHash != "",
		Enabled:               true,
	}
}

func (s *Service) Authenticate(username, password string, device DeviceInfo) (AuthResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !strings.EqualFold(strings.TrimSpace(username), s.username) || !verifyPassword(s.passwordHash, password) {
		return AuthResult{}, ErrInvalidCredentials
	}
	token, err := s.issueTokenLocked()
	if err != nil {
		return AuthResult{}, err
	}
	return AuthResult{
		User: User{
			Name:                  s.username,
			ServerId:              s.serverID,
			Id:                    userID,
			HasPassword:           true,
			HasConfiguredPassword: true,
			Enabled:               true,
		},
		SessionInfo: SessionInfo{
			Id:                 uuid.NewString(),
			UserId:             userID,
			UserName:           s.username,
			DeviceId:           device.DeviceID,
			DeviceName:         device.Device,
			Client:             device.Client,
			ApplicationVersion: device.Version,
			LastActivityDate:   time.Now().UTC().Format(embyDateLayout),
			IsActive:           true,
		},
		AccessToken: token,
		ServerId:    s.serverID,
	}, nil
}

func (s *Service) issueTokenLocked() (string, error) {
	now := time.Now()
	claims := jwt.RegisteredClaims{
		Issuer:    tokenIssuer,
		Subject:   userID,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(embyTokenTTL)),
		ID:        uuid.NewString(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.tokenSecret)
}

func (s *Service) VerifyToken(token string) bool {
	if strings.TrimSpace(token) == "" {
		return false
	}
	s.mu.RLock()
	if !s.enabled {
		s.mu.RUnlock()
		return false
	}
	secret := append([]byte(nil), s.tokenSecret...)
	s.mu.RUnlock()
	parsed, err := jwt.ParseWithClaims(
		token,
		&jwt.RegisteredClaims{},
		func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithSubject(userID),
		jwt.WithExpirationRequired(),
	)
	return err == nil && parsed.Valid
}

func (s *Service) PublicSystemInfo() PublicSystemInfo {
	return PublicSystemInfo{
		ServerName:             serverName,
		Version:                serverVersion,
		ProductName:            productName,
		Id:                     s.serverID,
		StartupWizardCompleted: true,
		OperatingSystem:        runtime.GOOS,
	}
}

func (s *Service) SystemInfo() SystemInfo {
	return SystemInfo{
		PublicSystemInfo:   s.PublicSystemInfo(),
		Architecture:       runtime.GOARCH,
		EnvironmentVersion: runtime.Version(),
	}
}

var authorizationField = regexp.MustCompile(`([A-Za-z0-9_-]+)=("([^"]*)"|([^,]*))`)

// ParseAuthorization extracts Emby client and device fields from an
// X-Emby-Authorization or Authorization header value.
func ParseAuthorization(header string) DeviceInfo {
	var info DeviceInfo
	for _, match := range authorizationField.FindAllStringSubmatch(header, -1) {
		key := strings.ToLower(match[1])
		value := strings.TrimSpace(match[3])
		if value == "" {
			value = strings.TrimSpace(match[4])
		}
		switch key {
		case "client":
			info.Client = value
		case "device":
			info.Device = value
		case "deviceid":
			info.DeviceID = value
		case "version":
			info.Version = value
		case "token":
			info.Token = value
		}
	}
	return info
}
