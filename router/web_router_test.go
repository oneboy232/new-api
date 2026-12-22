package router

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
)

func TestRenderIndexPageUsesConfiguredSystemName(t *testing.T) {
	previous := common.SystemName
	t.Cleanup(func() {
		common.SystemName = previous
	})
	common.SystemName = "Eazy Router"

	page := []byte(`<html><head><title>New API</title><meta name="title" content="New API" /></head></html>`)
	rendered := string(renderIndexPage(page))

	assert.Contains(t, rendered, "<title>Eazy Router</title>")
	assert.Contains(t, rendered, `<meta name="title" content="Eazy Router" />`)
}

func TestRenderIndexPageEscapesSystemName(t *testing.T) {
	previous := common.SystemName
	t.Cleanup(func() {
		common.SystemName = previous
	})
	common.SystemName = "Eazy <Router> & Co"

	page := []byte(`<title>New API</title><meta name="title" content="New API" />`)
	rendered := string(renderIndexPage(page))

	assert.Contains(t, rendered, "<title>Eazy &lt;Router&gt; &amp; Co</title>")
	assert.Contains(t, rendered, `content="Eazy &lt;Router&gt; &amp; Co"`)
}
