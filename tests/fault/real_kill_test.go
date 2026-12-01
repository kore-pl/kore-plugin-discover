//go:build linux

// 真实 SIGKILL 用例（task-171）：真实探测目标（宿主进程）被外部 kill -9 杀死，
// 生产 discover.services 的真实执行面（/proc/<pid>/comm 扫描 + /proc/net/tcp 监听表 +
// runningDecision 判定）必须如实反映死亡，而不是残留"运行中"的假象。
//
// 探测目标选 catalog 的 memcached 条目（宿主 comm=memcached、端口 11211）：
//   - 本机没有 memcached 进程与 11211 监听（用例前置核对，命中即 skip 并打印原因）；
//   - 替身是把 /usr/bin/sleep 复制成 memcached 放进探测 PATH 再 exec——bin 与
//     /proc/<pid>/comm 双命中，生产 found=true（source=which）、running=true（宿主
//     comm 扫描命中，无需监听端口）；
//   - kill -9 并 Wait 回收后 /proc 条目消失，bin 恒在而 comm 消失 → 生产复扫
//     found=true、running=false，并给出「未检测到 Memcached 宿主进程，且宿主 11211
//     端口未监听」的可读文案——running 的翻转只能来自真实 comm 扫描，归因干净。
//
// 契约关系（task-183 · matrix-retirement ②）：kill 类的协议映射（killContract，
// helper_test.go）是合成矩阵的映射护栏——只读探测面没有 kill 类执行面错误的真实
// 协议生产者；本用例承接的是 kill 的物理面：探测目标真被 SIGKILL 且生产视图如实翻转。
//
// 门控：默认 `go test` 打印 skip 原因后跳过；真实注入由
// `KORE_REAL_FAULT=1 go test -count=1 ./tests/fault/...` 单独验收。
package fault

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

// TestRealKill9ProbeTargetKilledAndObserved 真实 SIGKILL：生产拉起可见的探测目标被
// 外部 kill -9，生产 Services 先报 running=true、回收后复扫报 running=false + 可读文案。
func TestRealKill9ProbeTargetKilledAndObserved(t *testing.T) {
	requireRealFault(t)
	sleepBin := requireRealBin(t, "sleep", "复现命令 `cp $(command -v sleep) <dir>/memcached && <dir>/memcached 300` + `kill -9 <pid>`")

	// 生产执行面：真实 hostSource。探测 PATH 只放替身目录，memcached 的 bin 命中
	// 只可能来自替身，found/running 的翻转只能来自真实 /proc comm 扫描，归因干净。
	dir := t.TempDir()
	rt := probe.NewRuntime(probe.Options{PathDirs: []string{dir}}, nil)

	// 前置核对：本机当前没有 memcached 运行迹象。若已有（comm 或 11211 监听），
	// 「未运行 → 运行 → 被杀」的场景无法构造，如实 skip 并打印原因。
	before := findRealService(t, realServices(t, rt), realKillProbeID)
	if before.Running {
		skipRealFault(t, "不可用环境：本机已有 "+realKillProbeID+" 运行迹象（running=true，hint="+
			before.RunningHint+"），无法构造「未运行→运行→被杀」场景；请先停掉该服务或换一台干净宿主复现")
	}

	// 造真实探测目标：把 sleep 二进制复制为 memcached 放进探测 PATH 后 exec——
	// bin 命中 + comm 命中。
	standin := filepath.Join(dir, realKillProbeID)
	if err := copyRealFile(sleepBin, standin); err != nil {
		t.Fatalf("复制 sleep 二进制为探测目标替身失败：%v", err)
	}
	if err := os.Chmod(standin, 0o755); err != nil {
		t.Fatalf("chmod 替身失败：%v", err)
	}
	cmd := exec.Command(standin, "300")
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动探测目标替身失败：%v", err)
	}
	pid := cmd.Process.Pid
	requireRealPIDAlive(t, pid)
	if comm := realCommOf(t, pid); comm != realKillProbeID {
		t.Fatalf("/proc/%d/comm=%q，期望 %q（替身身份不成立，生产 comm 扫描将看不到它）", pid, comm, realKillProbeID)
	}

	// 生产复扫：探测目标活着 → running=true（宿主 comm 命中，无需监听端口）。
	live := findRealService(t, realServices(t, rt), realKillProbeID)
	if !live.Found || !live.Running {
		t.Fatalf("探测目标 pid=%d 在跑时生产清单未如实反映（found=%v running=%v source=%q hint=%q）",
			pid, live.Found, live.Running, live.Source, live.RunningHint)
	}
	t.Logf("真实 SIGKILL 证据（前半）：生产 /proc 扫描认出替身 pid=%d comm=%s → id=%s running=true（source=%q）",
		pid, realKillProbeID, realKillProbeID, live.Source)

	// 真实 kill -9，并由本用例（父进程）Wait 回收——僵尸仍占 /proc 条目会让生产扫描
	// 继续看到 comm，回收是「生产视图里真的消失」的前提。
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill -9 真实探测目标 pid=%d 失败：%v", pid, err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatalf("探测目标替身被 SIGKILL 后 Wait 未报错（期望 signal: killed）")
	}
	requireRealProcessReaped(t, pid)

	// 生产复扫：bin 恒在而 comm 消失 → found=true、running=false + 可读文案
	// （小白能看懂为什么判为未运行）——running 的翻转只能来自真实 comm 扫描。
	dead := findRealService(t, realServices(t, rt), realKillProbeID)
	if !dead.Found {
		t.Fatalf("探测目标回收后生产清单把已安装命令也判为未安装（found=false，bin=%q）", dead.Bin)
	}
	if dead.Running {
		t.Fatalf("探测目标回收后生产清单仍报 running=true（hint=%q）", dead.RunningHint)
	}
	if !strings.Contains(dead.RunningHint, "未检测到") || !strings.Contains(dead.RunningHint, "11211") {
		t.Fatalf("死亡后的运行判定文案不可读（应说明未检测到宿主进程与 11211 端口未监听）：%q", dead.RunningHint)
	}

	t.Logf("真实 SIGKILL 证据（后半）：kill -9 pid=%d 并 Wait 回收后，生产 Services 复扫 → "+
		"id=%s found=true（bin=%q 恒在）、running=false，可读文案 %q；被杀目标即生产探测目标本身（comm=%s）",
		pid, realKillProbeID, dead.Bin, dead.RunningHint, realKillProbeID)
}

// copyRealFile 复制普通文件（内容 + 可执行位由调用方处理）。
func copyRealFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return nil
}
