package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFeishuQuotaIncreaseNotificationPayload(t *testing.T) {
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	originalHTTPClient := httpClient
	originalSystemName := common.SystemName
	t.Cleanup(func() {
		*fetchSetting = originalFetchSetting
		httpClient = originalHTTPClient
		common.SystemName = originalSystemName
	})
	fetchSetting.EnableSSRFProtection = false
	common.SystemName = "Test API"

	payloads := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		payloads <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	t.Cleanup(server.Close)
	httpClient = server.Client()

	notification := FeishuQuotaIncreaseNotification{
		Source:           "管理员调整额度",
		Mode:             "add",
		UserID:           7,
		Username:         "alice",
		OperatorID:       1,
		OperatorUsername: "root",
		BeforeQuota:      1000,
		AfterQuota:       1500,
	}
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	err := sendFeishuQuotaIncreaseNotification(server.URL, "test-secret", notification, now)
	require.NoError(t, err)

	var payload struct {
		Timestamp string `json:"timestamp"`
		Sign      string `json:"sign"`
		MsgType   string `json:"msg_type"`
		Content   struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	require.NoError(t, common.Unmarshal(<-payloads, &payload))
	assert.Equal(t, "text", payload.MsgType)
	assert.Equal(t, "1797930000", payload.Timestamp)
	assert.Equal(t, signFeishuWebhook("test-secret", now.Unix()), payload.Sign)
	assert.Contains(t, payload.Content.Text, "【Test API】用户额度增加通知")
	assert.Contains(t, payload.Content.Text, "用户：alice (ID: 7)")
	assert.Contains(t, payload.Content.Text, "操作：管理员调整额度（增加）")
	assert.Contains(t, payload.Content.Text, "调整前：")
	assert.Contains(t, payload.Content.Text, "本次增加：")
	assert.Contains(t, payload.Content.Text, "调整后：")
	assert.Contains(t, payload.Content.Text, "操作人：root (ID: 1)")
	assert.Contains(t, payload.Content.Text, "时间：2026-12-22 09:00:00")
}

func TestFeishuQuotaIncreaseNotificationRejectsErrorResponse(t *testing.T) {
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	originalHTTPClient := httpClient
	t.Cleanup(func() {
		*fetchSetting = originalFetchSetting
		httpClient = originalHTTPClient
	})
	fetchSetting.EnableSSRFProtection = false

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":19001,"msg":"invalid webhook"}`))
	}))
	t.Cleanup(server.Close)
	httpClient = server.Client()

	err := sendFeishuQuotaIncreaseNotification(server.URL, "test-secret", FeishuQuotaIncreaseNotification{
		Source:      "管理员补单",
		UserID:      8,
		Username:    "bob",
		BeforeQuota: 1000,
		AfterQuota:  2000,
		TradeNo:     "trade-123",
	}, time.Now())
	require.EqualError(t, err, "feishu webhook rejected the message: code=19001 msg=invalid webhook")
}

func TestFeishuWebhookSignatureMatchesKnownVector(t *testing.T) {
	assert.Equal(t, "wSds2BzzFIIGf/WrhUO+NI1q/9j+FRJd3JNHKAq0NZY=", signFeishuWebhook("test-secret", 1599360473))
}
