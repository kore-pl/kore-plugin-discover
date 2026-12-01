//go:build linux

// Package fault 对 discover 插件做四类故障断言（kill / timeout / disk / cgroup）：
// 断言面收敛到 faultContract 唯一真源——协议错误码 + 文案片段。合成注入
// （faultSource）与真实故障样本（real_*_test.go，KORE_REAL_FAULT 门控）共用
// 同一份契约对象，任一侧改协议码或文案，另一侧立刻变红
// （task-183 · matrix-retirement-audit §3.7 ② 契约同源）。
//
// 类别物理面的证据来源：
//   - kill：真实探测目标被外部 kill -9 并 Wait 回收后，生产 /proc 复扫 running
//     翻转 + 可读文案（real_kill_test.go）——真实面锁「kill 真的发生且生产如实反映」；
//   - timeout：真实慢探测替身被生产 exec 预算 SIGKILL（real_timeout_test.go），
//     整体预算面产出 E_UPSTREAM「探测超时」真实协议错误，与 timeoutContract 同契；
//   - disk / cgroup：本仓无生产写面与限额面（hostSource 只读、插件零落盘点、
//     无限额约束点），两类 cell 保留为 classify() 映射护栏并注明无物理面，
//     不补伪真实用例（见 disk_test.go / cgroup_test.go 注明）。
//
// 合成注入（faultSource）锁的是执行面故障 → classify() → 协议码映射：
// 三个方法（services / ports / summary）都把执行面故障映射成结构化协议错误，
// 而不是 panic 或"空清单=成功"的伪成功。
package fault

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// faultContract 是「同一故障、同一错误契约」的唯一真源：合成注入（faultSource）
// 与真实故障样本共用同一份期望——错误码 + 文案片段。
//
// 片段口径（task-183，断言只收紧不放宽）：
//   - 真实样本能产出协议错误的类别，片段取真实/合成两侧文案的稳定交集
//     （timeout：真实「探测超时：超出整体预算…」∩ 合成「调用超时: …」→「超时」）；
//   - 只有合成面可产出的类别，片段锁合成文案的稳定前缀全文
//     （kill：「进程被信号 9 终止」强于原「信号 9」；cgroup：「cgroup 限额触发」
//     强于原「cgroup」）。
//
// 为什么不在两条路径各写一份断言：期望收敛到一份契约常量后，任一侧改文案或
// 改码都会让另一条用例立刻变红（db-mysql faultContract 同款范式）。
type faultContract struct {
	code      string
	fragments []string
}

var (
	// killContract：kill 类执行面错误 → E_UPSTREAM「进程被信号 9 终止」。
	// 物理面由 real_kill_test.go 承接（探测目标真实被 kill -9，生产 /proc 复扫翻转）；
	// classify 的 FaultKill 分支在本仓没有真实协议面生产者（只读探测面不产出 kill 类
	// 执行面错误），该 cell 是「未来执行面报出 kill 类错误时协议码与文案不漂」的护栏锁。
	killContract = faultContract{
		code:      pluginapi.E_UPSTREAM,
		fragments: []string{"进程被信号 9 终止"},
	}
	// timeoutContract：超时类 → E_UPSTREAM，片段取真实/合成两侧交集「超时」。
	// 真实整体预算超时（real_timeout_test.go）与合成注入同契；真实面另在
	// real_timeout_test.go 硬断言「探测超时」生产文案（负向对照防分支误判）。
	timeoutContract = faultContract{
		code:      pluginapi.E_UPSTREAM,
		fragments: []string{"超时"},
	}
	// diskContract：磁盘满类执行面错误 → E_INTERNAL「磁盘满」。
	// 无物理面（本仓零落盘点）：该映射是护栏锁，物理真实性不声称、不补伪真实用例。
	diskContract = faultContract{
		code:      pluginapi.E_INTERNAL,
		fragments: []string{"磁盘满"},
	}
	// cgroupContract：cgroup 类执行面错误 → E_UNSUPPORTED「cgroup 限额触发」。
	// 无物理面（本仓无限额面）：该映射是护栏锁；E_UNSUPPORTED 语义是「插件不自建
	// cgroup 限额」，不是物理 OOM 的协议码。
	cgroupContract = faultContract{
		code:      pluginapi.E_UNSUPPORTED,
		fragments: []string{"cgroup 限额触发"},
	}
)

// faultSource 按注入类别让服务与端口两个执行面都失败。
type faultSource struct {
	kind probe.FaultKind
}

// Services 注入故障。
func (f faultSource) Services(context.Context) ([]probe.Service, error) {
	return nil, probe.NewFaultError(f.kind, "services 执行面故障")
}

// Listeners 注入故障。
func (f faultSource) Listeners(context.Context) ([]probe.ListeningPort, error) {
	return nil, probe.NewFaultError(f.kind, "listeners 执行面故障")
}

// healthySource 是无故障执行面：证明故障断言不是"永远失败"的假通过。
type healthySource struct{}

// Services 返回含 nginx 的服务清单。
func (healthySource) Services(context.Context) ([]probe.Service, error) {
	return []probe.Service{{ID: "nginx", Name: "Nginx", Found: true, Running: true, Port: 80}}, nil
}

// Listeners 返回 80 端口监听。
func (healthySource) Listeners(context.Context) ([]probe.ListeningPort, error) {
	return []probe.ListeningPort{{Port: 80, Addr: "0.0.0.0", Family: "ipv4", Listening: true}}, nil
}

// methods 是故障注入覆盖的三个方法。
var methods = []string{"discover.services", "discover.ports", "discover.summary"}

// newRuntime 构造指向注入执行面的 Runtime。
func newRuntime(src probe.Source) *probe.Runtime {
	return probe.NewRuntime(probe.Options{GOOS: "linux"}, src)
}

// assertFaultContract 断言一次失败符合契约：错误码相等且文案含全部片段。
// 合成矩阵（assertFault）与真实样本（real_timeout_test.go）都调它——契约只有一份。
func assertFaultContract(t *testing.T, code, message string, contract faultContract) {
	t.Helper()
	if code != contract.code {
		t.Fatalf("错误码=%q，期望 %q（message=%q）", code, contract.code, message)
	}
	for _, fragment := range contract.fragments {
		if !contains(message, fragment) {
			t.Fatalf("错误信息 %q 未含契约片段 %q（错误码 %q）", message, fragment, code)
		}
	}
}

// assertFault 对三个方法注入同一类故障，断言 nil 结果 + 符合契约的协议错误。
func assertFault(t *testing.T, kind probe.FaultKind, contract faultContract) {
	t.Helper()
	runtime := newRuntime(faultSource{kind: kind})
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			result, perr := runtime.Call(method, json.RawMessage(`{}`))
			if perr == nil {
				t.Fatalf("%s 注入 %s 后未返回错误（结果=%s）", method, kind, result)
			}
			if result != nil {
				t.Fatalf("%s 出错时不应带结果: %s", method, result)
			}
			assertFaultContract(t, perr.Code, perr.Message, contract)
		})
	}
}

// sanityNoFault 验证无故障时三个方法均正常返回，防止故障测试假通过。
func sanityNoFault(t *testing.T) {
	t.Helper()
	runtime := newRuntime(healthySource{})
	for _, method := range methods {
		result, perr := runtime.Call(method, nil)
		if perr != nil {
			t.Fatalf("无故障时 %s 意外返回错误: %+v", method, perr)
		}
		if len(result) == 0 {
			t.Fatalf("无故障时 %s 返回空结果", method)
		}
	}
}

// contains 是 strings.Contains 的本地封装，避免每个 fault 文件重复 import strings。
func contains(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// verifyErrorContract 断言错误体是标准协议结构（code 与 message 均非空）。
func verifyErrorContract(t *testing.T, perr *pluginapi.Error) {
	t.Helper()
	if perr == nil {
		t.Fatal("错误体为 nil")
	}
	if perr.Code == "" || perr.Message == "" {
		t.Fatalf("错误体字段不完整: %+v", perr)
	}
}
