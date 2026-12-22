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
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.QuotaData{}))

	require.NoError(t, database.Create(&model.User{Username: "alice", Password: "password", Quota: 500000, AffCode: "alice-code"}).Error)
	require.NoError(t, database.Create(&model.User{Username: "bob", Password: "password", Quota: 250000, AffCode: "bob-code"}).Error)

	location := time.FixedZone("CST", 8*60*60)
	now := time.Date(2026, 12, 22, 9, 30, 0, 0, location)
	quotaRows := []model.QuotaData{
		{Username: "alice", ModelName: "model-a", CreatedAt: now.Add(-time.Hour).Unix(), TokenUsed: 100, Count: 2, Quota: 20000, CacheReadTokens: 10, CacheCreationTokens: 20},
		{Username: "bob", ModelName: "model-b", CreatedAt: now.Add(-2 * time.Hour).Unix(), TokenUsed: 50, Count: 1, Quota: 5000, CacheReadTokens: 5, CacheCreationTokens: 5},
		{Username: "alice", ModelName: "outside-window", CreatedAt: now.Add(-25 * time.Hour).Unix(), TokenUsed: 999, Count: 9, Quota: 99999},
	}
	require.NoError(t, database.Create(&quotaRows).Error)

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

	content := buildModelUsageReportContent(report)
	assert.Contains(t, content, "**总数：** 3")
	assert.Contains(t, content, "**总额度：** $0.0500")
	assert.Contains(t, content, "**总 TOKEN 数：** 150")
	assert.Contains(t, content, "**缓存读取：** 15")
	assert.Contains(t, content, "**缓存写入：** 25")
	assert.Contains(t, content, "**平均 RPM：** 0.00")
	assert.Contains(t, content, "**平均 TPM：** 0.10")
	assert.Contains(t, content, "model-a：100 tokens（2 次）")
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
