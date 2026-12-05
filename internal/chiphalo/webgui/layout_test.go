package webgui

import (
	"strings"
	"testing"
)

func TestSubscriptionsHostAutomaticTestsWithoutOverview(t *testing.T) {
	page := string(index)
	for _, want := range []string{
		`const PAGES=[["subs","订阅"],["keys","API Keys"],["usage","用量"]];`,
		`let page="subs";`,
		`<section class="section" id="testTasks"></section>`,
		`renderTestTasks($("#testTasks"));`,
		`current=()=>panel.isConnected&&page==="subs"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing subscription layout contract: %s", want)
		}
	}
	for _, removed := range []string{"renderOverview", `["overview",`, `["tests",`, "workspaceSubtitle", "两周期包含重叠调用", "两个周期包含重叠调用"} {
		if strings.Contains(page, removed) {
			t.Fatalf("removed GUI content is still present: %s", removed)
		}
	}
}
