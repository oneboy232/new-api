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
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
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

type modelUsageReportHealth struct {
	SuccessRate  float64
	AvgLatencyMs int64
	AvgTps       float64
}

type modelUsageReportChannel struct {
	ChannelId           int                     `gorm:"column:channel_id"`
	ChannelName         string                  `gorm:"-"`
	Calls               int64                   `gorm:"column:calls"`
	Quota               int64                   `gorm:"column:quota"`
	Tokens              int64                   `gorm:"column:tokens"`
	CacheReadTokens     int64                   `gorm:"column:cache_read_tokens"`
	CacheCreationTokens int64                   `gorm:"column:cache_creation_tokens"`
	Health              *modelUsageReportHealth `gorm:"-"`
}

type modelUsageReportChannelModel struct {
	ChannelId int    `gorm:"column:channel_id"`
	ModelName string `gorm:"column:model_name"`
	Calls     int64  `gorm:"column:calls"`
}

type modelUsageReport struct {
	Start time.Time
	End   time.Time
	modelUsageReportTotals
	Health      *modelUsageReportHealth
	ModelHealth map[string]modelUsageReportHealth
	Models      []modelUsageReportModel
	Channels    []modelUsageReportChannel
	Users       []modelUsageReportUser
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

	if err := model.DB.Table("quota_data").
		Select(`channel_id,
			COALESCE(SUM(count), 0) AS calls,
			COALESCE(SUM(quota), 0) AS quota,
			COALESCE(SUM(token_used), 0) AS tokens,
			COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens`).
		Where("created_at >= ? AND created_at <= ?", start, end).
		Group("channel_id").
		Order("SUM(count) DESC, channel_id ASC").
		Scan(&report.Channels).Error; err != nil {
		return nil, err
	}

	if err := loadModelUsageReportChannelNames(report); err != nil {
		return nil, err
	}
	if err := fillModelUsageReportHealth(report, start, end); err != nil {
		return nil, err
	}
	return report, nil
}

func loadModelUsageReportChannelNames(report *modelUsageReport) error {
	if len(report.Channels) == 0 {
		return nil
	}
	var rows []struct {
		Id   int    `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	if err := model.DB.Table("channels").Select("id, name").Scan(&rows).Error; err != nil {
		return err
	}
	names := make(map[int]string, len(rows))
	for _, row := range rows {
		names[row.Id] = row.Name
	}
	for i := range report.Channels {
		channel := &report.Channels[i]
		channel.ChannelName = names[channel.ChannelId]
		if channel.ChannelName == "" {
			channel.ChannelName = fmt.Sprintf("渠道 #%d", channel.ChannelId)
		}
	}
	return nil
}

func fillModelUsageReportHealth(report *modelUsageReport, start, end int64) error {
	health, err := perfmetrics.QuerySummaryAll(int(modelUsageReportWindow.Hours()), nil)
	if err != nil {
		return err
	}
	report.ModelHealth = make(map[string]modelUsageReportHealth, len(health.Models))
	for _, model := range health.Models {
		report.ModelHealth[model.ModelName] = modelUsageReportHealth{
			SuccessRate:  model.SuccessRate,
			AvgLatencyMs: model.AvgLatencyMs,
			AvgTps:       model.AvgTps,
		}
	}
	if health.Summary != nil {
		report.Health = &modelUsageReportHealth{
			SuccessRate:  health.Summary.SuccessRate,
			AvgLatencyMs: health.Summary.AvgLatencyMs,
			AvgTps:       health.Summary.AvgTps,
		}
	}
	if len(report.Channels) == 0 {
		return nil
	}
	if len(report.Channels) == 1 {
		report.Channels[0].Health = report.Health
		return nil
	}

	var channelModels []modelUsageReportChannelModel
	if err := model.DB.Table("quota_data").
		Select("channel_id, model_name, COALESCE(SUM(count), 0) AS calls").
		Where("created_at >= ? AND created_at <= ?", start, end).
		Group("channel_id, model_name").
		Scan(&channelModels).Error; err != nil {
		return err
	}
	modelCallsByChannel := make(map[int]map[string]int64)
	for _, row := range channelModels {
		if modelCallsByChannel[row.ChannelId] == nil {
			modelCallsByChannel[row.ChannelId] = make(map[string]int64)
		}
		modelCallsByChannel[row.ChannelId][row.ModelName] += row.Calls
	}
	for i := range report.Channels {
		channel := &report.Channels[i]
		channel.Health = weightedModelUsageHealth(report.ModelHealth, modelCallsByChannel[channel.ChannelId])
	}
	return nil
}

func weightedModelUsageHealth(modelHealth map[string]modelUsageReportHealth, modelCalls map[string]int64) *modelUsageReportHealth {
	var totalCalls int64
	var weightedSuccessRate, weightedLatency, weightedTps float64
	for modelName, calls := range modelCalls {
		health, ok := modelHealth[modelName]
		if !ok || calls <= 0 {
			continue
		}
		totalCalls += calls
		weightedSuccessRate += health.SuccessRate * float64(calls)
		weightedLatency += float64(health.AvgLatencyMs) * float64(calls)
		weightedTps += health.AvgTps * float64(calls)
	}
	if totalCalls == 0 {
		return nil
	}
	return &modelUsageReportHealth{
		SuccessRate:  weightedSuccessRate / float64(totalCalls),
		AvgLatencyMs: int64(weightedLatency / float64(totalCalls)),
		AvgTps:       weightedTps / float64(totalCalls),
	}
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

	content.WriteString("**性能健康**\n")
	if report.Health == nil {
		content.WriteString("- 过去 24 小时暂无性能健康数据\n\n")
	} else {
		fmt.Fprintf(&content, "- 成功率：%s ｜ 平均延迟：%s ｜ 吞吐量：%s\n\n",
			formatModelUsageSuccessRate(report.Health.SuccessRate),
			formatModelUsageLatency(report.Health.AvgLatencyMs),
			formatModelUsageThroughput(report.Health.AvgTps),
		)
	}

	content.WriteString("**各模型 Token 消耗量**\n")
	if len(report.Models) == 0 {
		content.WriteString("- 过去 24 小时无模型调用\n")
	} else {
		for _, item := range report.Models {
			fmt.Fprintf(&content, "- %s：%s tokens（%s 次",
				item.ModelName,
				formatModelUsageCount(item.Tokens),
				formatModelUsageCount(item.Calls),
			)
			if health, ok := report.ModelHealth[item.ModelName]; ok {
				fmt.Fprintf(&content, "，成功率 %s", formatModelUsageSuccessRate(health.SuccessRate))
			}
			content.WriteString("）\n")
		}
	}

	content.WriteString("\n**各渠道**\n")
	if len(report.Channels) == 0 {
		content.WriteString("- 过去 24 小时无渠道调用\n")
	} else {
		for _, channel := range report.Channels {
			fmt.Fprintf(&content, "\n**%s（ID: %d）**\n", channel.ChannelName, channel.ChannelId)
			fmt.Fprintf(&content, "- 总数：%s ｜ 总额度：%s ｜ 总 TOKEN 数：%s\n",
				formatModelUsageCount(channel.Calls),
				formatModelUsageQuota(channel.Quota),
				formatModelUsageCount(channel.Tokens),
			)
			fmt.Fprintf(&content, "- 缓存读取：%s ｜ 缓存写入：%s\n",
				formatModelUsageCount(channel.CacheReadTokens),
				formatModelUsageCount(channel.CacheCreationTokens),
			)
			fmt.Fprintf(&content, "- 平均 RPM：%.2f ｜ 平均 TPM：%.2f\n",
				float64(channel.Calls)/modelUsageReportWindow.Minutes(),
				float64(channel.Tokens)/modelUsageReportWindow.Minutes(),
			)
			if channel.Health == nil {
				content.WriteString("- 性能健康：暂无数据\n")
			} else {
				fmt.Fprintf(&content, "- 性能健康：成功率 %s ｜ 平均延迟 %s ｜ 吞吐量 %s\n",
					formatModelUsageSuccessRate(channel.Health.SuccessRate),
					formatModelUsageLatency(channel.Health.AvgLatencyMs),
					formatModelUsageThroughput(channel.Health.AvgTps),
				)
			}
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

func formatModelUsageSuccessRate(rate float64) string {
	return fmt.Sprintf("%.2f%%", rate)
}

func formatModelUsageLatency(latencyMs int64) string {
	if latencyMs <= 0 {
		return "—"
	}
	if latencyMs >= 1000 {
		return fmt.Sprintf("%.2fs", float64(latencyMs)/1000)
	}
	return fmt.Sprintf("%dms", latencyMs)
}

func formatModelUsageThroughput(tps float64) string {
	if tps <= 0 {
		return "—"
	}
	if tps >= 1000 {
		return fmt.Sprintf("%.1fK t/s", tps/1000)
	}
	if tps < 10 {
		return fmt.Sprintf("%.2f t/s", tps)
	}
	return fmt.Sprintf("%.1f t/s", tps)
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
