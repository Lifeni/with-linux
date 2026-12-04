// Package theme 保存整个 TUI 共用的明暗色板。
//
// 主题只由终端背景色决定，不写配置；终端不响应时保持深色默认。
// 各渲染包在收到主题切换后重建自己的样式变量，避免把颜色散落在调用点。
package theme

// Palette 是一套完整色板。颜色值使用 256 色索引，SSH 终端兼容性比真彩稳定。
type Palette struct {
	Dark bool

	Title  string
	Value  string
	Border string
	Text   string
	Dim    string
	Amber  string
	Red    string
	Green  string
	Blue   string
	Cyan   string
	Host   string

	ButtonFg string
	ButtonBg string
	SearchFg string
	SearchBg string

	OverlayDim string
	FadeAccent string

	FrameTitle string
	FrameCPU   string
	FrameMem   string
	FrameDisk  string
	FrameNet   string
	FrameDock  string
	FrameCaddy string
	FrameOC    string
	FrameCC    string
	FrameDim   string
	DividerFg  string
	DividerBg  string
}

var darkPalette = Palette{
	Dark: true,

	Title:  "36",
	Value:  "252",
	Border: "240",
	Text:   "252",
	Dim:    "238",
	Amber:  "179",
	Red:    "174",
	Green:  "40",
	Blue:   "68",
	Cyan:   "36",
	Host:   "245",

	ButtonFg: "230",
	ButtonBg: "68",
	SearchFg: "16",
	SearchBg: "220",

	OverlayDim: "240",
	FadeAccent: "245",

	FrameTitle: "252",
	FrameCPU:   "65",
	FrameMem:   "101",
	FrameDisk:  "137",
	FrameNet:   "61",
	FrameDock:  "67",
	FrameCaddy: "66",
	FrameOC:    "73",
	FrameCC:    "68",
	FrameDim:   "240",
	DividerFg:  "230",
	DividerBg:  "68",
}

var lightPalette = Palette{
	Dark: false,

	Title:  "25",
	Value:  "235",
	Border: "250",
	Text:   "235",
	Dim:    "242",
	Amber:  "130",
	Red:    "124",
	Green:  "28",
	Blue:   "26",
	Cyan:   "30",
	Host:   "240",

	ButtonFg: "255",
	ButtonBg: "25",
	SearchFg: "232",
	SearchBg: "222",

	OverlayDim: "250",
	FadeAccent: "240",

	FrameTitle: "235",
	FrameCPU:   "25",
	FrameMem:   "90",
	FrameDisk:  "95",
	FrameNet:   "24",
	FrameDock:  "31",
	FrameCaddy: "30",
	FrameOC:    "91",
	FrameCC:    "26",
	FrameDim:   "250",
	DividerFg:  "255",
	DividerBg:  "25",
}

var current = darkPalette

// SetDark 切换全局色板；所有样式包随后用 Current 重建样式。
func SetDark(dark bool) {
	if dark {
		current = darkPalette
		return
	}
	current = lightPalette
}

// Current 返回当前色板副本。
func Current() Palette { return current }
