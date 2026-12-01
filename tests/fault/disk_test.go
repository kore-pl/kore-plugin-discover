//go:build linux

package fault

import (
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

// TestDiskFullFault 注入磁盘满，期望三个方法按 diskContract 返回 E_INTERNAL「磁盘满」。
//
// 无物理面注明（task-183 · matrix-retirement-audit §3.7 ②）：本仓生产执行面是只读
// 探测（hostSource 只提供 stat/read/glob，插件零落盘点、无临时写面），ENOSPC 没有
// 可注入的生产写路径——本 cell 保留为 classify() 的映射护栏：锁「若未来加落盘面，
// 磁盘类执行面故障仍映射 E_INTERNAL +『磁盘满』」，删除等于撤护栏；物理盘满的
// 真实用例不存在，也不补伪真实用例。
func TestDiskFullFault(t *testing.T) {
	assertFault(t, probe.FaultDisk, diskContract)
}
