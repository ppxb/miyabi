package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// bindJSON binds the JSON request body into a new instance of T.
// On failure, it attaches a 400 badRequest error to the context and returns false.
func bindJSON[T any](c *gin.Context) (T, bool) {
	var target T
	if err := c.ShouldBindJSON(&target); err != nil {
		c.Error(bindingError(err))
		return target, false
	}
	return target, true
}

// bindQuery binds query string parameters into a new instance of T.
// On failure, it attaches a 400 badRequest error to the context and returns false.
func bindQuery[T any](c *gin.Context) (T, bool) {
	var target T
	if err := c.ShouldBindQuery(&target); err != nil {
		c.Error(bindingError(err))
		return target, false
	}
	return target, true
}

// bindURI binds path parameters into a new instance of T.
// On failure, it attaches a 400 badRequest error to the context and returns false.
func bindURI[T any](c *gin.Context) (T, bool) {
	var target T
	if err := c.ShouldBindUri(&target); err != nil {
		c.Error(bindingError(err))
		return target, false
	}
	return target, true
}

// respond outputs value with HTTP 200 OK, or attaches err to context if non-nil.
// A successful nil value returns 204.
func respond(c *gin.Context, value any, err error) {
	respondWithStatus(c, http.StatusOK, value, err)
}

// accepted outputs value with HTTP 202 Accepted, or attaches err to context if non-nil.
// A successful nil value returns 204.
func accepted(c *gin.Context, value any, err error) {
	respondWithStatus(c, http.StatusAccepted, value, err)
}

// created outputs value with HTTP 201 Created, or attaches err to context if non-nil.
// A successful nil value returns 204.
func created(c *gin.Context, value any, err error) {
	respondWithStatus(c, http.StatusCreated, value, err)
}

// respondWithStatus outputs value with the given status code, attaches err to
// context if non-nil, or returns 204 when a successful response has no content.
func respondWithStatus(c *gin.Context, status int, value any, err error) {
	if err != nil {
		c.Error(err)
		return
	}
	if value == nil {
		c.Status(http.StatusNoContent)
		c.Writer.WriteHeaderNow()
		return
	}
	if signer := imageSignerFor(c); signer != nil {
		value = signer.signResponse(value)
	}
	c.JSON(status, value)
}

const imageSignerContextKey = "miyabi.imageSigner"

func imageSigningMiddleware(signer *ImageSigner) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(imageSignerContextKey, signer)
		c.Next()
	}
}

func imageSignerFor(c *gin.Context) *ImageSigner {
	value, ok := c.Get(imageSignerContextKey)
	if !ok {
		return nil
	}
	signer, _ := value.(*ImageSigner)
	return signer
}

// noStore returns a middleware setting Cache-Control: no-store header.
func noStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// writeCachedImage writes body with a content-hash ETag and a private
// Cache-Control max-age, answering a matching If-None-Match with 304.
func writeCachedImage(c *gin.Context, body []byte, contentType string, maxAge int) {
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, max-age="+strconv.Itoa(maxAge))
	if etagMatches(c.Request.Header.Values("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, contentType, body)
}

// etagMatches applies the weak comparison If-None-Match requires.
func etagMatches(headers []string, etag string) bool {
	for _, header := range headers {
		for _, candidate := range strings.Split(header, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
				return true
			}
		}
	}
	return false
}
