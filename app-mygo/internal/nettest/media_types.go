package nettest

import "time"

// MediaStatus is the outcome of one streaming/service unlock probe.
type MediaStatus string

const (
	MediaUnlocked MediaStatus = "unlocked" // 完整解锁
	MediaPartial  MediaStatus = "partial"  // 仅自制/部分内容或仅部分功能
	MediaBlocked  MediaStatus = "blocked"  // 不可用/地区限制
	MediaFailed   MediaStatus = "failed"   // 探测失败（网络/超时/页面变化）
	MediaSkipped  MediaStatus = "skipped"  // 未执行
)

// MediaItem is one service's result.
type MediaItem struct {
	ID, Name string // stable id ("netflix","disney","youtube-premium",...) and display name
	Group    string // "video" | "music" | "ai" | "social" | "other"
	Status   MediaStatus
	Region   string // ISO country code of the detected unlock region, may be empty
	Detail   string // one sentence (Chinese), e.g. 「仅解锁自制剧」「该地区不可用（HK）」
	Ms       int    // probe time in milliseconds
	// Diag is a desensitised diagnosis for failed items (status codes, final host and path, header names, the first
	// visible text of the page; no IP, cookie or full body). The panel offers it as "copy diagnostics". Empty otherwise.
	Diag    string
	Checked string // date the rule was last verified, "2026-11-14"; hints that rules may be stale
}

// MediaResult is the result of a streaming unlock test (test_result kind "media").
type MediaResult struct {
	IP      string
	Version int // 4 or 6
	At      time.Time
	Items   []MediaItem
	Summary struct{ Unlocked, Partial, Blocked, Failed int }
	Notes   []string // e.g. 「主机没有 curl，已跳过」「IPv6 不可用」
}
