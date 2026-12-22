package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCollectModelUsageReport(t *testing.T) {
	previousDB := model.DB
	previousDisplay := operation_setting.GetGeneralSetting().QuotaDisplayType
	t.Cleanup(func() {
		model.DB = previousDB
		operation_setting.GetGeneralSetting().QuotaDisplayType = previousDisplay
	})
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = database
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.QuotaData{}, &model.Channel{}, &model.PerfMetric{}))

	require.NoError(t, database.Create(&model.User{Username: "alice", Password: "password", Quota: 500000, AffCode: "alice-code"}).Error)
	require.NoError(t, database.Create(&model.User{Username: "bob", Password: "password", Quota: 250000, AffCode: "bob-code"}).Error)
	require.NoError(t, database.Create(&model.Channel{Id: 1, Name: "channel-a", Key: "test"}).Error)

	location := time.FixedZone("CST", 8*60*60)
	now := time.Now().In(location)
	quotaRows := []model.QuotaData{
		{Username: "alice", ModelName: "model-a", ChannelID: 1, CreatedAt: now.Add(-time.Hour).Unix(), TokenUsed: 100, Count: 2, Quota: 20000, CacheReadTokens: 10, CacheCreationTokens: 20},
		{Username: "bob", ModelName: "model-b", ChannelID: 1, CreatedAt: now.Add(-2 * time.Hour).Unix(), TokenUsed: 50, Count: 1, Quota: 5000, CacheReadTokens: 5, CacheCreationTokens: 5},
		{Username: "alice", ModelName: "outside-window", ChannelID: 1, CreatedAt: now.Add(-25 * time.Hour).Unix(), TokenUsed: 999, Count: 9, Quota: 99999},
	}
	require.NoError(t, database.Create(&quotaRows).Error)
	bucket := now.Unix() - now.Unix()%3600
	perfRows := []model.PerfMetric{
		{ModelName: "model-a", Group: "default", BucketTs: bucket, RequestCount: 2, SuccessCount: 2, TotalLatencyMs: 2000, OutputTokens: 100, GenerationMs: 1000},
		{ModelName: "model-b", Group: "default", BucketTs: bucket, RequestCount: 1, SuccessCount: 0, TotalLatencyMs: 500},
	}
	require.NoError(t, database.Create(&perfRows).Error)

	report, err := collectModelUsageReport(now)
	require.NoError(t, err)
	assert.Equal(t, int64(3), report.Calls)
	assert.Equal(t, int64(150), report.Tokens)
	assert.Equal(t, int64(25000), report.Quota)
	assert.Equal(t, int64(15), report.CacheReadTokens)
	assert.Equal(t, int64(25), report.CacheCreationTokens)
	require.Len(t, report.Models, 2)
	assert.Equal(t, "model-a", report.Models[0].ModelName)
	assert.Equal(t, int64(100), report.Models[0].Tokens)
	assert.Equal(t, int64(2), report.Models[0].Calls)
	require.Len(t, report.Users, 2)
	assert.Equal(t, "alice", report.Users[0].Username)
	assert.Equal(t, int64(500000), report.Users[0].Quota)
	require.NotNil(t, report.Health)
	assert.Equal(t, 66.67, report.Health.SuccessRate)
	assert.Equal(t, int64(833), report.Health.AvgLatencyMs)
	assert.Equal(t, 100.0, report.Health.AvgTps)
	require.Len(t, report.Channels, 1)
	assert.Equal(t, "channel-a", report.Channels[0].ChannelName)
	assert.Equal(t, int64(3), report.Channels[0].Calls)
	assert.Equal(t, int64(150), report.Channels[0].Tokens)
	assert.Equal(t, int64(25000), report.Channels[0].Quota)
	require.NotNil(t, report.Channels[0].Health)
	assert.Equal(t, report.Health.SuccessRate, report.Channels[0].Health.SuccessRate)

	content := buildModelUsageReportContent(report)
	assert.Contains(t, content, "**总数：** 3")
	assert.Contains(t, content, "**总额度：** $0.0500")
	assert.Contains(t, content, "**总 TOKEN 数：** 150")
	assert.Contains(t, content, "**缓存读取：** 15")
	assert.Contains(t, content, "**缓存写入：** 25")
	assert.Contains(t, content, "**平均 RPM：** 0.00")
	assert.Contains(t, content, "**平均 TPM：** 0.10")
	assert.Contains(t, content, "**性能健康**")
	assert.Contains(t, content, "- 成功率：66.67% ｜ 平均延迟：833ms ｜ 吞吐量：100.0 t/s")
	assert.Contains(t, content, "model-a：100 tokens（2 次，成功率 100.00%）")
	assert.Contains(t, content, "**channel-a（ID: 1）**")
	assert.Contains(t, content, "- 性能健康：成功率 66.67% ｜ 平均延迟 833ms ｜ 吞吐量 100.0 t/s")
	assert.Contains(t, content, "alice（ID:")
	assert.NotContains(t, content, "outside-window")
	assert.NotContains(t, content, "999")
}

func TestNextModelUsageReportTime(t *testing.T) {
	location := time.FixedZone("CST", 8*60*60)
	before := time.Date(2026, 12, 22, 9, 29, 0, 0, location)
	assert.Equal(t, time.Date(2026, 12, 22, 9, 30, 0, 0, location), nextModelUsageReportTime(before))

	at := time.Date(2026, 12, 22, 9, 30, 0, 0, location)
	assert.Equal(t, time.Date(2026, 12, 23, 9, 30, 0, 0, location), nextModelUsageReportTime(at))
}
