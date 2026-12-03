package api

import (
	"context"
	"mime"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/subtitle"
)

type subtitleFileStub struct {
	SubtitleManager
	text subtitle.SubtitleText
}

func (stub *subtitleFileStub) Text(context.Context, int) (subtitle.SubtitleText, error) {
	return stub.text, nil
}

func TestSubtitleFileEncodesContentDispositionFilename(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, name := range []string{`中文 "字幕".srt`, `my "best" sub.srt`} {
		router := gin.New()
		router.GET("/subtitle-file/:trackID",
			subtitleFileHandler(&subtitleFileStub{text: subtitle.SubtitleText{Name: name, Text: "body"}}, "", NewAccessGateService("", "")))

		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/subtitle-file/9", nil))

		if response.Code != http.StatusOK {
			t.Fatalf("%q: status = %d", name, response.Code)
		}
		disposition := response.Header().Get("Content-Disposition")
		mediaType, params, err := mime.ParseMediaType(disposition)
		if err != nil {
			t.Fatalf("%q: parse Content-Disposition %q: %v", name, disposition, err)
		}
		if mediaType != "inline" || params["filename"] != name {
			t.Fatalf("%q: parsed media type %q filename %q", name, mediaType, params["filename"])
		}
	}
}
