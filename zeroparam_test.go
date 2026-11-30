package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// zeroParamRecordingSource 是 probe.Source 的 fake 级替身：只返回固定清单，
// 并记录执行面是否被真正调用；不读 /proc、不执行命令、不联网、不需要 root（G-29）。
type zeroParamRecordingSource struct {
	servicesCalls  int
	listenersCalls int
}

// Services 返回一条固定的 nginx 记录，并累计调用次数。
func (f *zeroParamRecordingSource) Services(context.Context) ([]probe.Service, error) {
	f.servicesCalls++
	return []probe.Service{{
		ID: "nginx", Name: "Nginx", Found: true, Running: true, Port: 80,
		VersionSource: probe.VersionSourceClient, ClientVersion: "1.24.0",
	}}, nil
}

// Listeners 返回空端口清单，并累计调用次数。
func (f *zeroParamRecordingSource) Listeners(context.Context) ([]probe.ListeningPort, error) {
	f.listenersCalls++
	return []probe.ListeningPort{}, nil
}

// TestServicesZeroParamNotInvalid 是 G-33 判据 A1（写操作零参数不得返回 E_INVALID）的
// in-process 回归证明。
//
// 诚实口径（为什么不测“写方法”）：discover 是纯只读插件——info.json 的四个方法
// （services / ports / summary / config.get）全部声明 system:read，本仓没有写方法、
// config.set 或 write/admin 能力，因此不存在“零参数写操作”这个字面对象。本用例不编造
// 一个用户没要求的目标（例如猜一个服务去启停），那才是 UX 事故。它选择插件的主行动
// 入口 discover.services：该方法契约上不需要任何入参（refresh 只是可选开关），
// 传真正的零参数（Params 完全省略，而非 {}）就是本插件最诚实的最小输入。
//
// 全程 in-process + fake 级替身：直接调与真实请求同一入口 dispatch()，注入记录型
// Source，证明执行面真的被调用（fake 记录到一次 Services），结果可解码为服务清单，
// 且不是 E_INVALID；不碰任何真实系统状态（G-29）。A1 允许 success /
// E_NEED_ROOT / E_UNAVAILABLE / E_CONFIRM_REQUIRED，本用例真实契约是 success。
func TestServicesZeroParamNotInvalid(t *testing.T) {
	fake := &zeroParamRecordingSource{}
	discovery := probe.NewRuntime(probe.Options{GOOS: "linux"}, fake)

	// 真正的零参数：Params 完全不设置（nil / 零值），与前端“点一下就发现”一致。
	request := &pluginapi.Request{
		Type:   pluginapi.TypeRequest,
		ID:     "zp-services",
		ReqID:  "zp-services",
		Method: "discover.services",
	}
	response, shutdown := dispatch(request, testConfig(), discovery, testLogger())
	if shutdown {
		t.Fatal("零参数探测不应触发 kore.shutdown")
	}
	if response == nil {
		t.Fatal("dispatch 返回 nil 响应")
	}
	if response.Error != nil {
		if response.Error.Code == pluginapi.E_INVALID {
			t.Fatalf("零参数探测返回 E_INVALID（违反 G-33 A1）: %s", response.Error.Message)
		}
		if response.Error.Code != pluginapi.E_NEED_ROOT &&
			response.Error.Code != "E_UNAVAILABLE" &&
			response.Error.Code != "E_CONFIRM_REQUIRED" {
			t.Fatalf("零参数探测返回不允许的错误: code=%s message=%s",
				response.Error.Code, response.Error.Message)
		}
		t.Logf("零参数探测返回允许的环境性错误 code=%s message=%s",
			response.Error.Code, response.Error.Message)
		return
	}

	// 证明执行平面真的被走到（不是被参数校验挡回后的空成功）：fake 记录到一次 Services。
	if fake.servicesCalls != 1 {
		t.Fatalf("fake 执行面收到 %d 次 Services，期望 1 次", fake.servicesCalls)
	}

	var services []probe.Service
	if err := json.Unmarshal(response.Result, &services); err != nil {
		t.Fatalf("解析零参数探测结果失败: %v (%s)", err, response.Result)
	}
	if len(services) != 1 || services[0].ID != "nginx" || !services[0].Found {
		t.Fatalf("零参数探测结果不符合 fake 预置: %+v", services)
	}
}
