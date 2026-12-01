//go:build linux

package fault

import (
	"encoding/json"
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

// TestKillFault 注入 kill -9（进程被信号终止），期望三个方法按 killContract 返回
// E_UPSTREAM「进程被信号 9 终止」。
//
// 样本来源注明（task-183）：协议映射 cell 锁 classify 的 FaultKill 分支；真实 kill
// 的物理面由 real_kill_test.go 承接（真实探测目标被外部 kill -9 + Wait 回收后，
// 生产 /proc 复扫 running 翻转 + 可读文案）——只读探测面没有 kill 类执行面错误的
// 真实协议生产者，本 cell 是映射护栏，不声称证明物理真实性。
func TestKillFault(t *testing.T) {
	assertFault(t, probe.FaultKill, killContract)
}

// TestKillFaultContract 单独验证 kill 故障的错误体结构完整且符合 killContract。
func TestKillFaultContract(t *testing.T) {
	runtime := newRuntime(faultSource{kind: probe.FaultKill})
	_, perr := runtime.Call("discover.services", json.RawMessage(`{}`))
	verifyErrorContract(t, perr)
	assertFaultContract(t, perr.Code, perr.Message, killContract)
}
