package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
)

const (
	feishuTopUpWebhookURLEnv    = "FEISHU_TOPUP_WEBHOOK_URL"
	feishuTopUpWebhookSecretEnv = "FEISHU_TOPUP_WEBHOOK_SECRET"
)

type FeishuQuotaIncreaseNotification struct {
	Source           string
	Mode             string
	UserID           int
	Username         string
	OperatorID       int
	OperatorUsername string
	BeforeQuota      int
	AfterQuota       int
	TradeNo          string
}

func (notification FeishuQuotaIncreaseNotification) text(now time.Time) string {
	operation := strings.TrimSpace(notification.Source)
	if operation == "" {
		operation = "管理员调整额度"
	}
	switch notification.Mode {
	case "add":
		operation += "（增加）"
	case "override":
		operation += "（覆盖设置）"
	}

	username := strings.TrimSpace(notification.Username)
	if username == "" {
		username = fmt.Sprintf("用户 #%d", notification.UserID)
	}
	operator := strings.TrimSpace(notification.OperatorUsername)
	if operator == "" {
		operator = "未知管理员"
	}

	var message strings.Builder
	fmt.Fprintf(&message, "【%s】用户额度增加通知\n", common.SystemName)
	fmt.Fprintf(&message, "用户：%s (ID: %d)\n", username, notification.UserID)
	fmt.Fprintf(&message, "操作：%s\n", operation)
	fmt.Fprintf(&message, "调整前：%s\n", logger.FormatQuota(notification.BeforeQuota))
	fmt.Fprintf(&message, "本次增加：%s\n", logger.FormatQuota(notification.AfterQuota-notification.BeforeQuota))
	fmt.Fprintf(&message, "调整后：%s\n", logger.FormatQuota(notification.AfterQuota))
	if notification.TradeNo != "" {
		fmt.Fprintf(&message, "订单号：%s\n", notification.TradeNo)
	}
	fmt.Fprintf(&message, "操作人：%s (ID: %d)\n", operator, notification.OperatorID)
	fmt.Fprintf(&message, "时间：%s", now.Format("2006-01-02 15:04:05"))
	return message.String()
}

// NotifyFeishuQuotaIncrease sends a best-effort Feishu notice after an admin
// increases a user's quota. The config comes from the environment to keep the
// webhook secret out of the repository, and a delivery failure never affects
// the already committed quota change.
func NotifyFeishuQuotaIncrease(notification FeishuQuotaIncreaseNotification) {
	webhookURL := strings.TrimSpace(os.Getenv(feishuTopUpWebhookURLEnv))
	if webhookURL == "" {
		return
	}
	webhookSecret := strings.TrimSpace(os.Getenv(feishuTopUpWebhookSecretEnv))
	if webhookSecret == "" {
		common.SysError(common.LogText("failed to send Feishu quota increase notification for user %d: webhook signing secret is not configured", notification.UserID))
		return
	}

	go func() {
		if err := sendFeishuQuotaIncreaseNotification(webhookURL, webhookSecret, notification, time.Now()); err != nil {
			common.SysError(common.LogText("failed to send Feishu quota increase notification for user %d: %s", notification.UserID, err.Error()))
		}
	}()
}

func signFeishuWebhook(secret string, timestamp int64) string {
	key := strconv.FormatInt(timestamp, 10) + "\n" + secret
	mac := hmac.New(sha256.New, []byte(key))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func sendFeishuQuotaIncreaseNotification(webhookURL string, webhookSecret string, notification FeishuQuotaIncreaseNotification, now time.Time) error {
	payload := map[string]any{
		"msg_type": "text",
		"content": map[string]any{
			"text": notification.text(now),
		},
	}
	return sendSignedFeishuPayload(webhookURL, webhookSecret, payload, now)
}

func sendSignedFeishuPayload(webhookURL string, webhookSecret string, payload map[string]any, now time.Time) error {
	if strings.TrimSpace(webhookURL) == "" {
		return nil
	}
	if strings.TrimSpace(webhookSecret) == "" {
		return fmt.Errorf("feishu webhook signing secret is missing")
	}
	if err := ValidateSSRFProtectedFetchURL(webhookURL); err != nil {
		return fmt.Errorf("feishu webhook URL rejected")
	}

	signed := make(map[string]any, len(payload)+2)
	for key, value := range payload {
		signed[key] = value
	}
	signed["timestamp"] = strconv.FormatInt(now.Unix(), 10)
	signed["sign"] = signFeishuWebhook(webhookSecret, now.Unix())
	payloadBytes, err := common.Marshal(signed)
	if err != nil {
		return fmt.Errorf("failed to marshal feishu webhook payload")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("failed to create feishu webhook request")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := GetSSRFProtectedHTTPClient().Do(req)
	if err != nil {
		// Do not include the webhook URL in the error: its path is the secret
		// that authorizes messages to the Feishu bot.
		return fmt.Errorf("feishu webhook request failed")
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("feishu webhook returned HTTP %d", resp.StatusCode)
	}

	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if len(body) > 0 && common.Unmarshal(body, &result) == nil && result.Code != 0 {
		return fmt.Errorf("feishu webhook rejected the message: code=%d msg=%s", result.Code, result.Msg)
	}
	return nil
}
