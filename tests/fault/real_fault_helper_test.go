//go:build linux

// 真实故障套件（task-171）的公共夹具：KORE_REAL_FAULT=1 门控、skip 原文打印、
// 生产路径调用与进程回收断言。
//
// discover 生产执行面是只读探测（hostFS 只提供 stat/read/glob，插件自身零落盘点），
// 因此四类硬检查中该仓可落地的真实注入是两类：
//   - kill：真实探测目标（宿主进程）被 SIGKILL，生产 Services 的 /proc 扫描如实反映死亡；
//   - timeout：真实慢探测命令被生产 exec 预算（OverallTimeout / CommandTimeout）终止。
//
// disk（ENOSPC）与 cgroup 在本仓没有可注入的生产写路径/限额面，不补伪真实用例；
// 存量模拟注入用例（assertFault 面，faultContract 契约同源）与本套件互补，继续由
// 门禁实跑；两类 cell 保留为 classify() 映射护栏并注明无物理面
// （task-183 · matrix-retirement ②）。
//
// 门控：未开启时 `go test ./tests/fault/...` 只跑模拟注入用例，真实用例打印 skip 原因
// （含可复现命令）后跳过。skip 不是通过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
package fault

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

const (
	// realFaultGate 是真实故障套件的环境门控：只有值为 "1" 时才真正注入。
	realFaultGate = "KORE_REAL_FAULT"

	// realCallBudget 是等待生产方法收敛的上限：注入故障后方法必须返回，不能挂住。
	realCallBudget = 30 * time.Second

	// realPIDWaitTimeout 是等待替身把自身 PID 写入文件的上限。
	realPIDWaitTimeout = 10 * time.Second

	// realKillProbeID 是真实 kill 用例的探测目标服务 id（catalog 中的 memcached 条目）。
	realKillProbeID = "memcached"
)

// requireRealFault 检查门控；未开启时 skip 并打印原因。
// 原因用 fmt.Printf 主动打印：不加 -v 的 `go test` 不显示 Skip 消息，门控跳过必须在
// 默认输出里可见——否则「静默跳过」和「真的通过」在日志上无法区分。
func requireRealFault(t *testing.T) {
	t.Helper()
	if os.Getenv(realFaultGate) == "1" {
		return
	}
	reason := fmt.Sprintf(
		"环境门控未开启：只有 %s=1 才运行真实故障用例；当前 %s=%q（默认 go test 不碰真实子进程与探测目标/生产预算终止）",
		realFaultGate, realFaultGate, os.Getenv(realFaultGate))
	fmt.Printf("[SKIP] %s: %s\n", t.Name(), reason)
	t.Skip(reason)
}

// skipRealFault 打印 skip 原因（含复现命令与原始输出）并跳过当前用例。
// 只用于「环境确实不具备」的场景（如宿主不支持 user+mount 命名空间），
// 门控未开启不走这里（走 requireRealFault）。
func skipRealFault(t *testing.T, reason string) {
	t.Helper()
	fmt.Printf("[SKIP] %s: %s\n", t.Name(), reason)
	t.Skip(reason)
}

// requireRealBin 返回 PATH 中的可执行文件绝对路径；缺失时 skip 并打印复现命令。
func requireRealBin(t *testing.T, name, hint string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		skipRealFault(t, fmt.Sprintf("不可用环境：PATH 中无 %s（%v）；%s", name, err, hint))
	}
	return path
}

// writeRealScript 写一个 0755 的可执行脚本文件，返回其绝对路径。
func writeRealScript(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("写入真实替身脚本 %s 失败：%v", path, err)
	}
	return path
}

// waitRealPIDFile 轮询读取替身登记的 PID 文件，直到超时；PID 文件是替身死前写好的
// 普通文件，进程死亡不影响读取。
func waitRealPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(realPIDWaitTimeout)
	var lastErr error
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			var pid int
			if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); scanErr == nil && pid > 0 {
				return pid
			}
			lastErr = fmt.Errorf("PID 文件内容非法：%q", string(data))
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 %s 超时（%s）：%v", path, realPIDWaitTimeout, lastErr)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// requireRealPIDAlive 断言真实进程在注入前还活着（不是陈旧 PID）。
func requireRealPIDAlive(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("真实进程 pid=%d 在注入前已不存在（%v）", pid, err)
	}
}

// requireRealProcessReaped 断言进程已被回收：kill(pid, 0) 必须是 ESRCH。
// 僵尸进程仍占 /proc 条目，未回收会让生产 /proc 扫描继续看到 comm。
func requireRealProcessReaped(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("真实进程 pid=%d 未被回收（kill(pid,0)=%v，期望 ESRCH）", pid, err)
	}
}

// realCommOf 读取 /proc/<pid>/comm（测试侧身份取证，生产扫描用的是同一份数据源）。
func realCommOf(t *testing.T, pid int) string {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		t.Fatalf("读取 /proc/%d/comm 失败：%v", pid, err)
	}
	return strings.TrimSpace(string(data))
}

// realServices 走生产 Runtime 调一次 discover.services（refresh=true 绕过 30s 缓存），
// 返回解码后的服务清单。执行面是真实 hostSource（真实 /proc、/proc/net/tcp、固定 argv）。
func realServices(t *testing.T, rt *probe.Runtime) []probe.Service {
	t.Helper()
	raw, perr := rt.Call("discover.services", json.RawMessage(`{"refresh":true}`))
	if perr != nil {
		t.Fatalf("discover.services 返回错误（code=%s message=%s）", perr.Code, perr.Message)
	}
	if len(raw) == 0 {
		t.Fatal("discover.services 返回空结果")
	}
	var services []probe.Service
	if err := json.Unmarshal(raw, &services); err != nil {
		t.Fatalf("discover.services 结果解码失败：%v（原文 %.200s）", err, raw)
	}
	return services
}

// findRealService 按插件 id 取服务条目；缺失即硬失败（catalog 收敛时用例会大声失败）。
func findRealService(t *testing.T, services []probe.Service, id string) probe.Service {
	t.Helper()
	for _, service := range services {
		if service.ID == id {
			return service
		}
	}
	t.Fatalf("服务清单中无 id=%q 的条目（catalog 形状变化时需同步更新本套件）", id)
	return probe.Service{}
}

// realCallOutcome 是一次生产方法调用的返回（异步包装，供需要在调用中途注入故障的用例用）。
type realCallOutcome struct {
	raw  json.RawMessage
	perr *pluginapi.Error
}

// callRealServicesAsync 在 goroutine 里跑一次生产 discover.services。
func callRealServicesAsync(rt *probe.Runtime) <-chan realCallOutcome {
	out := make(chan realCallOutcome, 1)
	go func() {
		raw, perr := rt.Call("discover.services", json.RawMessage(`{"refresh":true}`))
		out <- realCallOutcome{raw: raw, perr: perr}
	}()
	return out
}

// awaitRealCall 在预算内收结果；超时即失败（故障注入后方法必须收敛，不能挂住）。
func awaitRealCall(t *testing.T, out <-chan realCallOutcome) realCallOutcome {
	t.Helper()
	select {
	case outcome := <-out:
		return outcome
	case <-time.After(realCallBudget):
		t.Fatalf("真实故障注入后 discover.services 在 %s 内未返回（挂住）", realCallBudget)
		return realCallOutcome{}
	}
}
