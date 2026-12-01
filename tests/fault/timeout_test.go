//go:build linux

package fault

import (
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

// TestTimeoutFault 注入调用超时，期望三个方法按 timeoutContract 返回 E_UPSTREAM。
//
// 样本来源注明（task-183）：契约片段「超时」是真实/合成两侧文案的稳定交集——
// 真实整体预算超时样本（real_timeout_test.go，KORE_REAL_FAULT=1 门控）的
// 「探测超时：超出整体预算，请重试或缩小探测范围」与本 cell 的「调用超时: …」
// 共用 timeoutContract，任一侧改码/文案两侧同红。
func TestTimeoutFault(t *testing.T) {
	assertFault(t, probe.FaultTimeout, timeoutContract)
}

// TestTimeoutSanity 无故障时三个方法正常返回，防止超时测试假通过。
func TestTimeoutSanity(t *testing.T) {
	sanityNoFault(t)
}
