package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

func CloseResponseBodyGracefully(httpResponse *http.Response) {
	if httpResponse == nil || httpResponse.Body == nil {
		return
	}
	err := httpResponse.Body.Close()
	if err != nil {
		common.SysError(common.LogText("failed to close response body: %s", err.Error()))
	}
}

func upstreamRequestIdHeader(c *gin.Context) string {
	if c == nil {
		return ""
	}
	setting, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	if !ok {
		return ""
	}
	return strings.TrimSpace(setting.UpstreamRequestIdHeader)
}

// CaptureUpstreamRequestId records the upstream request ID from a response.
// A channel-configured header takes precedence; when it is absent or empty,
// the default X-Oneapi-Request-Id header is used.
func CaptureUpstreamRequestId(c *gin.Context, header http.Header, configuredHeader string) {
	if c == nil {
		return
	}
	if headerName := strings.TrimSpace(configuredHeader); headerName != "" {
		if upstreamId := header.Get(headerName); upstreamId != "" {
			c.Set(common.UpstreamRequestIdKey, upstreamId)
			return
		}
	}
	if upstreamId := header.Get(common.RequestIdKey); upstreamId != "" {
		c.Set(common.UpstreamRequestIdKey, upstreamId)
	}
}

// ShouldCopyUpstreamHeader checks whether a given upstream response header
// should be copied to the client response. It returns false for Content-Length
// (managed separately) and X-Oneapi-Request-Id (to preserve the local instance
// ID). The default header is captured into the Gin context for later logging;
// a channel-configured upstream request ID header is captured too and is still
// copied to the client response.
func ShouldCopyUpstreamHeader(c *gin.Context, k string, v []string) bool {
	if strings.EqualFold(k, "Content-Length") {
		return false
	}
	if strings.EqualFold(k, common.RequestIdKey) {
		if c != nil && len(v) > 0 && v[0] != "" {
			// Keep the old overwrite behavior when no custom header is
			// configured. With one, avoid letting this fallback replace an ID
			// already captured from the configured header.
			if upstreamRequestIdHeader(c) == "" || c.GetString(common.UpstreamRequestIdKey) == "" {
				c.Set(common.UpstreamRequestIdKey, v[0])
			}
		}
		return false
	}
	if headerName := upstreamRequestIdHeader(c); headerName != "" &&
		strings.EqualFold(k, headerName) && c != nil && len(v) > 0 && v[0] != "" {
		c.Set(common.UpstreamRequestIdKey, v[0])
	}
	return true
}

func IOCopyBytesGracefully(c *gin.Context, src *http.Response, data []byte) {
	if c.Writer == nil {
		return
	}

	body := io.NopCloser(bytes.NewBuffer(data))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the httpClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	if src != nil {
		for k, v := range src.Header {
			if !ShouldCopyUpstreamHeader(c, k, v) {
				continue
			}
			c.Writer.Header().Set(k, v[0])
		}
	}

	// set Content-Length header manually BEFORE calling WriteHeader
	c.Writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))

	// Write header with status code (this sends the headers)
	if src != nil {
		c.Writer.WriteHeader(src.StatusCode)
	} else {
		c.Writer.WriteHeader(http.StatusOK)
	}

	_, err := io.Copy(c.Writer, body)
	if err != nil {
		logger.LogError(c, common.LogText("failed to copy response body: %s", err.Error()))
	}
	c.Writer.Flush()
}
