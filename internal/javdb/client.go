package javdb

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"sync"
	"time"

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
	gate          *netx.RequestGate
	media         *netx.Client
	webDetails    *ttlcache.Cache[string, domain.MovieDetail]
	detailFetches singleflight.Group
	transport     jsonTransport
	fetch         *netx.Client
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

	gate := netx.NewRequestGate(rate.NewLimiter(defaultRate, defaultBurst))
	fetch, err := netx.NewFingerprint(options.Proxy, options.Timeout, netx.Config{
		Source:        "javdb",
		Gate:          gate,
		MaxBody:       maxResponseBodyBytes,
		Status:        apiStatus,
		RetryCooldown: true,
		SkipWait:      true,
	})
	if err != nil {
		return nil, fmt.Errorf("create JavDB fingerprint client: %w", err)
	}
	client := &Client{
		gate:       gate,
		media:      newMediaClient(options),
		webDetails: ttlcache.New[string, domain.MovieDetail](5*time.Minute, 128),
		fetch:      fetch,
		deviceUUID: options.DeviceUUID,
	}
	transport, err := newTransport(apiBaseURL, fetch, options)
	if err != nil {
		fetch.Close()
		client.media.Close()
		return nil, err
	}
	client.transport = transport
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

// Close releases idle API and image connections and stops proxy watching.
func (c *Client) Close() {
	if c.fetch != nil {
		c.fetch.Close()
	}
	if c.media != nil {
		c.media.Close()
	}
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
