package javdb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"sync"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/ttlcache"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

type jsonTransport interface {
	getJSON(context.Context, string, url.Values, any) error
	closeIdleConnections()
}

// Client is the JavDB App API client for the single public host. It uses the
// web pages for detail and the optional account token only for category APIs.
type Client struct {
	limiter       *rate.Limiter
	cooldownMu    sync.Mutex
	cooldownUntil time.Time
	media         *resty.Client
	webDetails    *ttlcache.Cache[string, domain.MovieDetail]
	detailFetches singleflight.Group
	transport     jsonTransport
	fingerprint   *netx.ProxiedFingerprintClient
	stopProxy     context.CancelFunc
	deviceUUID    string

	authMu         sync.RWMutex
	loginMu        sync.Mutex
	username       string
	password       string
	token          string
	tokenExpiresAt time.Time
	// onSessionInvalid persists the loss of a rejected token; set once at startup.
	onSessionInvalid func(token string)
}

func New(options Options) (*Client, error) {
	if options.DeviceUUID == "" {
		return nil, errors.New("JavDB device UUID is required")
	}
	if _, err := uuid.Parse(options.DeviceUUID); err != nil {
		return nil, fmt.Errorf("parse JavDB device UUID: %w", err)
	}
	if options.Timeout < 0 {
		return nil, errors.New("JavDB timeout must not be negative")
	}
	if options.Timeout == 0 {
		options.Timeout = defaultTimeout
	}

	fingerprint, err := netx.NewProxiedFingerprintClient(options.Proxy, netx.FingerprintOptions{Timeout: options.Timeout, CookieJar: true})
	if err != nil {
		return nil, fmt.Errorf("create JavDB fingerprint client: %w", err)
	}
	client := &Client{
		limiter:     rate.NewLimiter(defaultRate, defaultBurst),
		media:       newMediaClient(options),
		webDetails:  ttlcache.New[string, domain.MovieDetail](5*time.Minute, 128),
		fingerprint: fingerprint,
		deviceUUID:  options.DeviceUUID,
	}
	transport, err := newTransport(apiBaseURL, fingerprint, options)
	if err != nil {
		fingerprint.Close()
		return nil, err
	}
	client.transport = transport

	if options.Proxy != nil {
		proxyCtx, stop := context.WithCancel(context.Background())
		client.stopProxy = stop
		go client.watchProxy(proxyCtx)
	}
	return client, nil
}

// NewDeviceUUID creates a device identifier to persist in settings.
func NewDeviceUUID() (string, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return "", fmt.Errorf("create JavDB device UUID: %w", err)
	}
	return id.String(), nil
}

// RestoreDevice loads persisted App API device credentials without registering.
func (c *Client) RestoreDevice(device DeviceCredentials) {
	if transport, ok := c.transport.(*transport); ok {
		transport.setDevice(device)
	}
}

// SetDevicePersister registers a callback invoked after a new device registration.
func (c *Client) SetDevicePersister(persist func(DeviceCredentials)) {
	if transport, ok := c.transport.(*transport); ok {
		transport.setDevicePersister(persist)
	}
}

// watchProxy refreshes the fingerprint client when the configured proxy changes.
func (c *Client) watchProxy(ctx context.Context) {
	c.fingerprint.Watch(ctx.Done(), func() {
		if err := c.fingerprint.Refresh(); err != nil {
			slog.WarnContext(ctx, "refresh JavDB proxy client", "error", err)
		}
	})
}

// Close releases idle API and image connections.
func (c *Client) Close() {
	if c.stopProxy != nil {
		c.stopProxy()
	}
	if c.fingerprint != nil {
		c.fingerprint.Close()
	}
	c.media.GetClient().CloseIdleConnections()
	if c.transport != nil {
		c.transport.closeIdleConnections()
	}
}

func (c *Client) getJSON(
	ctx context.Context,
	path string,
	params url.Values,
	destination any,
) error {
	deadline := time.Now().Add(maxRateLimitWait)
	for retries := 0; ; {
		if err := c.waitRequest(ctx, deadline); err != nil {
			return err
		}
		err := c.transport.getJSON(ctx, path, params, destination)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var response *HTTPError
		if errors.As(err, &response) && response.StatusCode == 429 {
			delay := response.RetryAfter
			if delay <= 0 {
				base := time.Second << retries
				delay = base + rand.N(base/2)
			}
			c.deferRequests(delay)
			if retries == maxRateLimitRetries {
				return err
			}
			retries++
			continue
		}
		return err
	}
}
