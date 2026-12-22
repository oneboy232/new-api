package service

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	modelUsageReportWebhookURLEnv    = "FEISHU_MODEL_USAGE_REPORT_WEBHOOK_URL"
	modelUsageReportWebhookSecretEnv = "FEISHU_MODEL_USAGE_REPORT_WEBHOOK_SECRET"
	modelUsageReportLocation         = "Asia/Shanghai"
	modelUsageReportHour             = 9
	modelUsageReportMinute           = 30
	modelUsageReportWindow           = 24 * time.Hour
)

var modelUsageReportStartOnce sync.Once

type modelUsageReportModel struct {
	ModelName string `gorm:"column:model_name"`
	Tokens    int64  `gorm:"column:tokens"`
	Calls     int64  `gorm:"column:calls"`
}

type modelUsageReportUser struct {
	ID       int    `gorm:"column:id"`
	Username string `gorm:"column:username"`
	Quota    int64  `gorm:"column:quota"`
}

type modelUsageReportTotals struct {
	Calls               int64 `gorm:"column:calls"`
	Quota               int64 `gorm:"column:quota"`
	Tokens              int64 `gorm:"column:tokens"`
	CacheReadTokens     int64 `gorm:"column:cache_read_tokens"`
	CacheCreationTokens int64 `gorm:"column:cache_creation_tokens"`
}

type modelUsageReport struct {
	Start time.Time
	End   time.Time
	modelUsageReportTotals
	Models []modelUsageReportModel
	Users  []modelUsageReportUser
}

// StartModelUsageReportTask starts the master-only daily model usage report.
func StartModelUsageReportTask() {
	modelUsageReportStartOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(runModelUsageReportLoop)
	})
}

func runModelUsageReportLoop() {
	location := modelUsageReportTimezone()
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MODEL_USAGE_REPORT_RUN_ON_START")), "true") {
		sendModelUsageReportFromEnv(time.Now().In(location))
	}

	for {
		now := time.Now().In(location)
		next := nextModelUsageReportTime(now)
		time.Sleep(time.Until(next))

		for attempt := 0; attempt < 3; attempt++ {
			if sendModelUsageReportFromEnv(time.Now().In(location)) {
				break
			}
			if attempt < 2 {
				time.Sleep(time.Duration(attempt+1) * time.Minute)
			}
		}
	}
}

func modelUsageReportTimezone() *time.Location {
	location, err := time.LoadLocation(modelUsageReportLocation)
	if err != nil {
		return time.FixedZone(modelUsageReportLocation, 8*60*60)
	}
	return location
}

func nextModelUsageReportTime(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), modelUsageReportHour, modelUsageReportMinute, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func sendModelUsageReportFromEnv(now time.Time) bool {
	webhookURL := strings.TrimSpace(os.Getenv(modelUsageReportWebhookURLEnv))
	if webhookURL == "" {
		common.SysError(common.LogText("model usage report skipped: %s is not configured", modelUsageReportWebhookURLEnv))
		return false
	}
	webhookSecret := strings.TrimSpace(os.Getenv(modelUsageReportWebhookSecretEnv))
	if webhookSecret == "" {
		common.SysError(common.LogText("model usage report skipped: %s is not configured", modelUsageReportWebhookSecretEnv))
		return false
	}

	if err := sendModelUsageReport(webhookURL, webhookSecret, now); err != nil {
		common.SysError(common.LogText("model usage report send failed: %s", err.Error()))
		return false
	}
	common.SysLog(common.LogText("model usage report sent for %s", now.In(modelUsageReportTimezone()).Format("2006-01-02 15:04:05")))
	return true
}

func sendModelUsageReport(webhookURL string, webhookSecret string, now time.Time) error {
	report, err := collectModelUsageReport(now)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config": map[string]any{"wide_screen_mode": true},
			"header": map[string]any{
				"title": map[string]any{
					"tag":     "plain_text",
					"content": "模型调用日报（过去 24 小时）",
				},
				"template": "blue",
			},
			"elements": []any{
				map[string]any{
					"tag": "div",
					"text": map[string]any{
						"tag":     "lark_md",
						"content": buildModelUsageReportContent(report),
					},
				},
			},
		},
	}
	return sendSignedFeishuPayload(webhookURL, webhookSecret, payload, now)
}

func collectModelUsageReport(now time.Time) (*modelUsageReport, error) {
	report := &modelUsageReport{
		Start: now.Add(-modelUsageReportWindow),
		End:   now,
	}

	start, end := report.Start.Unix(), report.End.Unix()
	if err := model.DB.Table("quota_data").
		Select(`COALESCE(SUM(count), 0) AS calls,
			COALESCE(SUM(quota), 0) AS quota,
			COALESCE(SUM(token_used), 0) AS tokens,
			COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens`).
		Where("created_at >= ? AND created_at <= ?", start, end).
		Scan(&report.modelUsageReportTotals).Error; err != nil {
		return nil, err
	}

	if err := model.DB.Table("quota_data").
		Select("model_name, COALESCE(SUM(token_used), 0) AS tokens, COALESCE(SUM(count), 0) AS calls").
		Where("created_at >= ? AND created_at <= ?", start, end).
		Group("model_name").
		Order("SUM(token_used) DESC, model_name ASC").
		Scan(&report.Models).Error; err != nil {
		return nil, err
	}

	if err := model.DB.Table("users").
		Select("id, username, quota").
		Where("deleted_at IS NULL").
		Order("quota DESC, id ASC").
		Scan(&report.Users).Error; err != nil {
		return nil, err
	}
	return report, nil
}

func buildModelUsageReportContent(report *modelUsageReport) string {
	location := modelUsageReportTimezone()
	var content strings.Builder
	fmt.Fprintf(&content, "**统计区间：** %s ~ %s（%s）\n\n",
		report.Start.In(location).Format("2006-01-02 15:04:05"),
		report.End.In(location).Format("2006-01-02 15:04:05"),
		modelUsageReportLocation,
	)
	fmt.Fprintf(&content, "**总数：** %s\n", formatModelUsageCount(report.Calls))
	fmt.Fprintf(&content, "**总额度：** %s\n", formatModelUsageQuota(report.Quota))
	fmt.Fprintf(&content, "**总 TOKEN 数：** %s\n", formatModelUsageCount(report.Tokens))
	fmt.Fprintf(&content, "**缓存读取：** %s\n", formatModelUsageCount(report.CacheReadTokens))
	fmt.Fprintf(&content, "**缓存写入：** %s\n", formatModelUsageCount(report.CacheCreationTokens))
	fmt.Fprintf(&content, "**平均 RPM：** %.2f\n", float64(report.Calls)/modelUsageReportWindow.Minutes())
	fmt.Fprintf(&content, "**平均 TPM：** %.2f\n\n", float64(report.Tokens)/modelUsageReportWindow.Minutes())

	content.WriteString("**各模型 Token 消耗量**\n")
	if len(report.Models) == 0 {
		content.WriteString("- 过去 24 小时无模型调用\n")
	} else {
		for _, item := range report.Models {
			fmt.Fprintf(&content, "- %s：%s tokens（%s 次）\n",
				item.ModelName,
				formatModelUsageCount(item.Tokens),
				formatModelUsageCount(item.Calls),
			)
		}
	}

	content.WriteString("\n**各用户剩余额度**\n")
	if len(report.Users) == 0 {
		content.WriteString("- 暂无用户\n")
	} else {
		for _, user := range report.Users {
			fmt.Fprintf(&content, "- %s（ID: %d）：%s\n",
				user.Username,
				user.ID,
				formatModelUsageQuota(user.Quota),
			)
		}
	}
	return strings.TrimSpace(content.String())
}

func formatModelUsageCount(value int64) string {
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	digits := strconv.FormatInt(value, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return sign + digits
}

func formatModelUsageQuota(quota int64) string {
	value := float64(quota)
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		return fmt.Sprintf("¥%.4f", value/common.QuotaPerUnit*operation_setting.USDExchangeRate)
	case operation_setting.QuotaDisplayTypeCustom:
		rate := operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate
		if rate <= 0 {
			rate = 1
		}
		symbol := operation_setting.GetGeneralSetting().CustomCurrencySymbol
		if symbol == "" {
			symbol = "¤"
		}
		return fmt.Sprintf("%s%.4f", symbol, value/common.QuotaPerUnit*rate)
	case operation_setting.QuotaDisplayTypeTokens:
		return formatModelUsageCount(quota)
	default:
		return fmt.Sprintf("$%.4f", value/common.QuotaPerUnit)
	}
}
