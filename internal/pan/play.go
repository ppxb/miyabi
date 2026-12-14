package pan

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

const MediaUserAgent = "Miyabi/1.0"

type PlaySource struct {
	URL        string `json:"url"`
	Height     int    `json:"height"`
	Definition int    `json:"definition"`
}

func (client *Client) DownloadURL(ctx context.Context, accessToken, pickCode, userAgent string) (string, error) {
	type downloadURLWire struct {
		apiResponse
		Data map[string]struct {
			URL struct {
				URL string `json:"url"`
			} `json:"url"`
		} `json:"data"`
	}
	ua := strings.TrimSpace(userAgent)
	req := client.http.R().SetContext(ctx).SetAuthToken(accessToken).
		SetFormData(map[string]string{"pick_code": pickCode})
	if ua != "" {
		req.SetHeader("User-Agent", ua)
	} else {
		req.SetHeader("User-Agent", emptyUserAgentSentinel)
	}
	result, err := apiRequest[downloadURLWire](
		client,
		req,
		http.MethodPost,
		apiURL+"/open/ufile/downurl",
		"download URL",
	)
	if err != nil {
		return "", err
	}
	if len(result.Data) == 0 {
		return "", ErrDownloadUnavailable
	}
	if len(result.Data) != 1 {
		return "", fmt.Errorf("115 returned no unique download URL")
	}
	var address string
	for _, item := range result.Data {
		address = item.URL.URL
	}
	if address == "" {
		return "", ErrDownloadUnavailable
	}
	return address, nil
}

func (client *Client) PlayURL(ctx context.Context, accessToken, pickCode, userAgent string) ([]PlaySource, error) {
	type playURLWire struct {
		apiResponse
		Data struct {
			Sources []PlaySource `json:"video_url"`
		} `json:"data"`
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = emptyUserAgentSentinel
	}
	result, err := apiRequest[playURLWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken).
			SetHeader("User-Agent", ua).SetQueryParam("pick_code", pickCode),
		http.MethodGet,
		apiURL+"/open/video/play",
		"playback URLs",
	)
	if err != nil {
		return nil, err
	}
	if len(result.Data.Sources) == 0 {
		return nil, ErrTranscodeUnavailable
	}
	for _, source := range result.Data.Sources {
		if source.URL == "" || source.Height <= 0 {
			return nil, fmt.Errorf("115 returned incomplete playback source")
		}
	}
	return result.Data.Sources, nil
}

func (client *Client) OpenMedia(ctx context.Context, method, address string, headers http.Header) (*http.Response, error) {
	return OpenMedia(ctx, client.media, method, address, headers, "")
}

type mediaRequestError struct{ cause error }

func (mediaRequestError) Error() string     { return "media request failed" }
func (err mediaRequestError) Unwrap() error { return err.cause }

// OpenMedia streams CDN responses without the API rate limiter or OAuth headers.
// The caller owns the body, including for unsuccessful HTTP responses.
func OpenMedia(ctx context.Context, media *http.Client, method, address string, headers http.Header, defaultUserAgent string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, mediaRequestError{err}
	}
	userAgent := strings.TrimSpace(headers.Get("User-Agent"))
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept-Encoding", "identity")
	for _, name := range []string{"Range", "If-Range"} {
		if value := headers.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := media.Do(request)
	if err != nil {
		return nil, mediaRequestError{err}
	}
	return response, nil
}
