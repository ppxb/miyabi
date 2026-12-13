package pan

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/ppxb/miyabi/internal/domain"
)

// Public application identity used by JavdBviewed's OpenList scan login.
const openListAppID = "100197303"

type LoginState string

const (
	LoginWaiting    LoginState = "waiting"
	LoginScanned    LoginState = "scanned"
	LoginAuthorized LoginState = "authorized"
	LoginExpired    LoginState = "expired"
	LoginCanceled   LoginState = "canceled"
)

// Login keeps the provider's device code and PKCE verifier inside this package.
type Login struct {
	QRCode   []byte
	uid      string
	time     int64
	sign     string
	verifier string
}

type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// RefreshResponse is the OAuth response shared by PikPak and Guangya.
type RefreshResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

func (r RefreshResponse) Tokens(provider, previous string) (Tokens, error) {
	if invalidCredential(r.Error) {
		return Tokens{}, ErrUnauthorized
	}
	if r.Error != "" || r.AccessToken == "" {
		return Tokens{}, domain.E(domain.KindUpstream, provider+" 刷新令牌响应无效", nil)
	}
	return NewTokens(r.AccessToken, cmp.Or(r.RefreshToken, previous), r.ExpiresIn), nil
}

// NewTokens builds Tokens with an absolute expiry when expiresIn is positive.
func NewTokens(accessToken, refreshToken string, expiresIn int64) Tokens {
	tokens := Tokens{AccessToken: accessToken, RefreshToken: refreshToken}
	if expiresIn > 0 {
		tokens.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	return tokens
}

func (client *Client) BeginLogin(ctx context.Context) (*Login, error) {
	random := make([]byte, 48)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("generate 115 PKCE verifier: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(random)
	digest := sha256.Sum256([]byte(verifier))
	// 115 specifies base64(SHA256(verifier)) and the method name "sha256".
	challenge := base64.StdEncoding.EncodeToString(digest[:])
	data, err := authRequest[struct {
		UID  string `json:"uid"`
		Time int64  `json:"time"`
		Sign string `json:"sign"`
	}](client, client.http.R().SetContext(ctx).SetFormData(map[string]string{
		"client_id":             openListAppID,
		"code_challenge":        challenge,
		"code_challenge_method": "sha256",
	}), http.MethodPost, passportURL+"/open/authDeviceCode")
	if err != nil {
		return nil, err
	}
	if data.UID == "" || data.Time == 0 || data.Sign == "" {
		return nil, fmt.Errorf("115 authorization response is missing device code fields")
	}
	response, err := client.request(
		client.http.R().SetContext(ctx).SetQueryParam("uid", data.UID),
		http.MethodGet, qrcodeURL+"/api/1.0/web/1.0/qrcode",
	)
	if err != nil {
		return nil, err
	}
	if http.DetectContentType(response.Body()) != "image/png" {
		return nil, fmt.Errorf("115 did not return a PNG login QR code")
	}
	return &Login{
		QRCode: response.Body(), uid: data.UID, time: data.Time,
		sign: data.Sign, verifier: verifier,
	}, nil
}

func (client *Client) LoginStatus(ctx context.Context, login *Login) (LoginState, error) {
	data, err := authRequest[struct {
		Status int `json:"status"`
	}](client, client.http.R().SetContext(ctx).SetQueryParams(map[string]string{
		"uid":  login.uid,
		"time": strconv.FormatInt(login.time, 10),
		"sign": login.sign,
	}), http.MethodGet, qrcodeURL+"/get/status/")
	if err != nil {
		return "", err
	}
	// Only the statuses below say anything about the login. Everything else —
	// an empty payload, or a value we do not recognize — is a successful answer
	// that carries no news, so it must not abort a login the user is still
	// completing. The caller bounds how long it keeps waiting.
	switch data.Status {
	case 1:
		return LoginScanned, nil
	case 2:
		return LoginAuthorized, nil
	case -1:
		return LoginExpired, nil
	case -2:
		return LoginCanceled, nil
	default:
		return LoginWaiting, nil
	}
}

func (client *Client) ExchangeToken(ctx context.Context, login *Login) (Tokens, error) {
	return client.requestTokens(client.http.R().SetContext(ctx).SetFormData(map[string]string{
		"uid":           login.uid,
		"code_verifier": login.verifier,
	}), "/open/deviceCodeToToken", "")
}

func (client *Client) RefreshToken(ctx context.Context, refreshToken string) (Tokens, error) {
	return client.requestTokens(client.http.R().SetContext(ctx).SetFormData(map[string]string{
		"refresh_token": refreshToken,
	}), "/open/refreshToken", refreshToken)
}

func (client *Client) requestTokens(request *resty.Request, path, previousRefreshToken string) (Tokens, error) {
	issuedAt := time.Now()
	data, err := authRequest[struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}](client, request, http.MethodPost, passportURL+path)
	if err != nil {
		return Tokens{}, err
	}
	data.RefreshToken = cmp.Or(data.RefreshToken, previousRefreshToken)
	if data.AccessToken == "" || data.RefreshToken == "" || data.ExpiresIn <= 0 {
		return Tokens{}, fmt.Errorf("115 token response is missing credentials or expiry")
	}
	return Tokens{
		AccessToken: data.AccessToken, RefreshToken: data.RefreshToken,
		ExpiresAt: issuedAt.Add(time.Duration(data.ExpiresIn) * time.Second),
	}, nil
}
