package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestCaptureUpstreamRequestId(t *testing.T) {
	tests := []struct {
		name       string
		configured string
		header     http.Header
		want       string
	}{
		{
			name:   "uses default header when unconfigured",
			header: http.Header{common.RequestIdKey: {"default-id"}},
			want:   "default-id",
		},
		{
			name:       "uses configured header when present",
			configured: "X-Request-Id",
			header: http.Header{
				"X-Request-Id":      {"request-id"},
				common.RequestIdKey: {"default-id"},
			},
			want: "request-id",
		},
		{
			name:       "falls back when configured header is missing",
			configured: "X-Request-Id",
			header:     http.Header{common.RequestIdKey: {"default-id"}},
			want:       "default-id",
		},
		{
			name:       "falls back when configured header value is empty",
			configured: "X-Request-Id",
			header: http.Header{
				"X-Request-Id":      {""},
				common.RequestIdKey: {"default-id"},
			},
			want: "default-id",
		},
		{
			name:       "ignores whitespace around configured header name",
			configured: "  X-Request-Id  ",
			header:     http.Header{"X-Request-Id": {"request-id"}},
			want:       "request-id",
		},
		{
			name:       "matches configured header case-insensitively",
			configured: "x-request-id",
			header:     http.Header{"X-Request-Id": {"request-id"}},
			want:       "request-id",
		},
		{
			name:   "stays empty when neither header exists",
			header: http.Header{},
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			CaptureUpstreamRequestId(c, tt.header, tt.configured)
			assert.Equal(t, tt.want, c.GetString(common.UpstreamRequestIdKey))
		})
	}
}

func TestShouldCopyUpstreamHeaderCapturesConfiguredHeader(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		UpstreamRequestIdHeader: "x-request-id",
	})

	assert.True(t, ShouldCopyUpstreamHeader(c, "X-Request-Id", []string{"request-id"}))
	assert.Equal(t, "request-id", c.GetString(common.UpstreamRequestIdKey))
	assert.False(t, ShouldCopyUpstreamHeader(c, common.RequestIdKey, []string{"default-id"}))
	assert.Equal(t, "request-id", c.GetString(common.UpstreamRequestIdKey))

	fallback, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(fallback, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		UpstreamRequestIdHeader: "x-request-id",
	})
	assert.False(t, ShouldCopyUpstreamHeader(fallback, common.RequestIdKey, []string{"default-id"}))
	assert.Equal(t, "default-id", fallback.GetString(common.UpstreamRequestIdKey))
}
