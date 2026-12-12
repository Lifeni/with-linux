package cmdusage

import "github.com/Lifeni/with-linux/internal/provider"

// Labels 是三窗的显示标签，顺序与 Snapshot.Windows 一致（FINDINGS §6）。
var Labels = [3]string{"5h", "Week", "Month"}

// Snapshot 是渲染用量小面板需要的全部信息。
type Snapshot = provider.Snapshot

// Snapshot 返回当前用量状态的只读快照。
func (m Model) Snapshot() Snapshot {
	var windows [3]*Window
	if m.data != nil {
		windows = [3]*Window{m.data.FiveHour, m.data.Weekly, m.data.Monthly}
	}
	return provider.BuildSnapshot(m.providerState(), windows)
}
