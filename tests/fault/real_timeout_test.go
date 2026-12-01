//go:build linux

// 真实超时用例（task-171）：真实慢探测命令被生产 exec 预算终止，两种预算面各一例。
//
// discover 的版本探测走生产 newExecRunner（exec.CommandContext + Options 注入的预算 +
// WaitDelay）：替身是 PATH 目录下的真实可执行脚本（先把自身 PID 落盘，再 exec sleep），
// 被生产预算 SIGKILL 后由生产 CombinedOutput 的 Wait 回收。两个预算面：
//  1. 整体预算（OverallTimeout，Call 一次性 WithTimeout 的整体 ctx）：预算耗尽 →
//     detect 返回 ctx.Err() → classify → E_UPSTREAM「探测超时：超出整体预算…」，
//     错误可读且整次调用不挂死；
//  2. 命令预算（CommandTimeout，单条探测命令的上限）：单条命令到点被杀 →
//     该服务的客户端版本留空并显式降级（version_source=unknown），整表不因此报错，
//     也不把被杀命令的输出伪造成版本号。
//
// 契约同源（task-183 · matrix-retirement ②）：整体预算面的协议断言走 timeoutContract
// （helper_test.go），与合成 timeout cell（timeout_test.go）共用同一份期望——任一侧
// 改协议码或文案，两侧同红；真实面文案（「探测超时」）在本文件额外硬断言。
//
// 门控：默认 `go test` 打印 skip 原因后跳过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
package fault

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

const (
	// realTimeoutProbeID 是真实超时用例的替身命令名（catalog 中的 caddy 条目：
	// bin 经 PathDirs 命中即触发生产版本探测，无 ServerProbe 干扰）。
	realTimeoutProbeID = "caddy"

	// realTimeoutSleep 是替身自然退出的时长；真实超时必须远早于它发生。
	realTimeoutSleep = "30"
)

// realTimeoutStandin 是慢版本探测替身：登记自身 PID 后 exec sleep 等待生产预算。
func realTimeoutStandin() string {
	return `#!/bin/sh
printf '%s\n' "$$" > "$(dirname "$0")/standin.pid"
exec sleep ` + realTimeoutSleep + `
`
}

// TestRealTimeoutSlowVersionProbeAbortsReadable 真实超时（整体预算面）：慢替身把生产
// 整体预算耗尽 → E_UPSTREAM 可读错误 + 替身被生产路径 SIGKILL 并回收，调用不挂死。
func TestRealTimeoutSlowVersionProbeAbortsReadable(t *testing.T) {
	requireRealFault(t)
	requireRealBin(t, "sh", "复现命令 `sh -c 'printf \"%s\\n\" \"$$\" > standin.pid; exec sleep 30'`（由生产探测预算终止）")

	dir := t.TempDir()
	standin := writeRealScript(t, filepath.Join(dir, realTimeoutProbeID), realTimeoutStandin())
	_ = standin

	// 整体预算 3s：探测替身是 catalog 第 2 个条目，替身 exec 后 sleep 30s，
	// 预算到点由生产 CommandContext SIGKILL。CommandTimeout 设 30s 确保先到期的是整体预算。
	rt := probe.NewRuntime(probe.Options{
		PathDirs:       []string{dir},
		OverallTimeout: 3 * time.Second,
		CommandTimeout: 30 * time.Second,
	}, nil)

	start := time.Now()
	out := callRealServicesAsync(rt)
	pid := waitRealPIDFile(t, filepath.Join(dir, "standin.pid"))
	outcome := awaitRealCall(t, out)
	elapsed := time.Since(start)

	if outcome.perr == nil {
		t.Fatalf("整体预算耗尽后 discover.services 未返回错误（结果=%.200s）", outcome.raw)
	}
	// 真实样本与合成矩阵同契（task-183）：整体预算超时的协议面走 timeoutContract，
	// 与合成 timeout cell（timeout_test.go）共用同一份期望——任一侧改码/文案两侧同红。
	assertFaultContract(t, outcome.perr.Code, outcome.perr.Message, timeoutContract)
	// 真实面额外硬断言：整体预算耗尽的文案必须是真实面的「探测超时：超出整体预算…」，
	// 不得被 FaultError 注入路径的「调用超时: …」顶替（负向对照，防分支误判）。
	if !strings.Contains(outcome.perr.Message, "探测超时") {
		t.Fatalf("错误信息 %q 未含真实整体预算超时文案「探测超时」", outcome.perr.Message)
	}
	if elapsed < 3*time.Second {
		t.Fatalf("调用在 %s 内返回，早于整体预算 3s（超时没有真实发生，归因失真）", elapsed)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("调用耗时 %s，整体预算到点后仍未收敛（生产路径挂死）", elapsed)
	}

	// 替身被生产 exec 路径 SIGKILL 并由 CombinedOutput 的 Wait 回收：ESRCH 是证据。
	requireRealProcessReaped(t, pid)

	t.Logf("真实超时证据（整体预算面）：生产探测替身 pid=%d sleep 30s，整体预算 3s 到点 → "+
		"E_UPSTREAM %q；调用耗时 %s；kill(pid,0)=ESRCH（生产 CommandContext 已杀并回收）",
		pid, outcome.perr.Message, elapsed)
}

// TestRealTimeoutCommandBudgetDegradesVersion 真实超时（命令预算面）：单条探测命令到点
// 被生产 CommandTimeout 杀掉 → 该服务客户端版本留空并显式降级为 unknown，整表照常返回，
// 不挂死、不把被杀命令的输出伪造成版本号。
func TestRealTimeoutCommandBudgetDegradesVersion(t *testing.T) {
	requireRealFault(t)
	requireRealBin(t, "sh", "复现命令 `sh -c 'printf \"%s\\n\" \"$$\" > standin.pid; exec sleep 30'`（由生产命令预算终止）")

	dir := t.TempDir()
	writeRealScript(t, filepath.Join(dir, realTimeoutProbeID), realTimeoutStandin())

	// 命令预算 500ms：替身版本探测到点被杀；整体预算 20s 保证整体调用不受影响。
	rt := probe.NewRuntime(probe.Options{
		PathDirs:       []string{dir},
		OverallTimeout: 20 * time.Second,
		CommandTimeout: 500 * time.Millisecond,
	}, nil)

	start := time.Now()
	services := realServices(t, rt)
	elapsed := time.Since(start)
	if elapsed < 500*time.Millisecond {
		t.Fatalf("整表 %s 内返回，早于命令预算 500ms（超时没有真实发生，归因失真）", elapsed)
	}
	if elapsed > realCallBudget {
		t.Fatalf("整表调用耗时 %s，命令预算到点后仍未收敛（生产路径挂死）", elapsed)
	}

	// 替身条目：bin 命中替身、版本探测被预算杀掉 → 客户端版本留空 + 显式 unknown 降级。
	standinEntry := findRealService(t, services, realTimeoutProbeID)
	if !standinEntry.Found {
		t.Fatalf("替身 %s 未被生产探测识别为已安装（found=false）：%+v", realTimeoutProbeID, standinEntry)
	}
	if standinEntry.ClientVersion != "" {
		t.Fatalf("版本探测被生产预算杀掉后不得伪造成客户端版本（client_version=%q）", standinEntry.ClientVersion)
	}
	if standinEntry.VersionSource != probe.VersionSourceUnknown {
		t.Fatalf("version_source=%q，期望 unknown（显式降级，不冒充已探到版本）", standinEntry.VersionSource)
	}
	if !strings.HasSuffix(standinEntry.Bin, string(filepath.Separator)+realTimeoutProbeID) {
		t.Fatalf("条目 bin=%q 不是本用例替身（归因失真）", standinEntry.Bin)
	}

	// 替身被生产 exec 路径 SIGKILL 并回收：ESRCH 是证据。
	pid := waitRealPIDFile(t, filepath.Join(dir, "standin.pid"))
	requireRealProcessReaped(t, pid)

	t.Logf("真实超时证据（命令预算面）：生产 CommandTimeout=500ms 到点 SIGKILL 替身 pid=%d → "+
		"id=%s client_version 为空且 version_source=unknown（显式降级），整表 %s 内正常返回不挂死",
		pid, realTimeoutProbeID, elapsed)
}
