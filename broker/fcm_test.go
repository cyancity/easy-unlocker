package broker

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFCMPayloadCarriesRequestAndGateway(t *testing.T) {
	raw, err := json.Marshal(fcmPayload("device-token", "req-123", "https://broker.example.com/"))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Message struct {
			Token        string            `json:"token"`
			Notification map[string]string `json:"notification"`
			Data         map[string]string `json:"data"`
			Android      struct {
				Priority     string            `json:"priority"`
				Notification map[string]string `json:"notification"`
			} `json:"android"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Message.Token != "device-token" {
		t.Fatalf("token=%q", payload.Message.Token)
	}
	if payload.Message.Data["request_id"] != "req-123" {
		t.Fatalf("request_id=%q", payload.Message.Data["request_id"])
	}
	// 结尾斜杠要去掉，否则 App 拿它跟配对里的 URL 对不上
	if payload.Message.Data["gateway"] != "https://broker.example.com" {
		t.Fatalf("gateway=%q", payload.Message.Data["gateway"])
	}
	if payload.Message.Android.Notification["channel_id"] != "unlock_v2" {
		t.Fatalf("channel_id=%q", payload.Message.Android.Notification["channel_id"])
	}
	// 推送文案和载荷里都不能出现条目名 / 路径 / 用途
	body := string(raw)
	for _, leak := range []string{"OPENAI", "/tmp/", "修复"} {
		if strings.Contains(body, leak) {
			t.Fatalf("payload leaked %q: %s", leak, body)
		}
	}
}

func TestFCMPayloadOmitsEmptyGateway(t *testing.T) {
	raw, err := json.Marshal(fcmPayload("device-token", "req-123", ""))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Message struct {
			Data map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload.Message.Data["gateway"]; ok {
		t.Fatal("gateway should be omitted when not configured")
	}
}

func TestFCMPayloadDiskWriteDataOnly(t *testing.T) {
	raw, err := json.Marshal(fcmPayloadForNotification("fcm-tok-1", Notification{
		Kind:    "disk_write",
		EventID: "ev-123",
	}, "https://broker.example.com/"))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	msg := payload["message"].(map[string]any)
	if _, hasNotif := msg["notification"]; hasNotif {
		t.Fatalf("disk_write FCM must be data-only (no notification block): %s", string(raw))
	}
	android := msg["android"].(map[string]any)
	if android["priority"] != "HIGH" {
		t.Fatalf("android.priority=%v, want HIGH", android["priority"])
	}
	if _, hasAndroidNotif := android["notification"]; hasAndroidNotif {
		t.Fatalf("disk_write FCM must not contain android.notification: %s", string(raw))
	}
	data := msg["data"].(map[string]any)
	if data["kind"] != "disk_write" || data["event_id"] != "ev-123" || data["gateway"] != "https://broker.example.com" {
		t.Fatalf("unexpected disk_write data: %#v", data)
	}
	if len(data) != 3 {
		t.Fatalf("disk_write data must only contain kind/event_id/gateway, got %#v", data)
	}

	rawNoGW, err := json.Marshal(fcmPayloadForNotification("fcm-tok-1", Notification{
		Kind:    "disk_write",
		EventID: "ev-456",
	}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNoGW), "gateway") {
		t.Fatalf("empty gateway must be omitted: %s", string(rawNoGW))
	}
}

func TestFCMPayloadVaultWriteDataOnly(t *testing.T) {
	raw, err := json.Marshal(fcmPayloadForNotification("fcm-tok-1", Notification{
		Kind:    "vault_write",
		EventID: "ev-vault-1",
	}, "https://broker.example.com/"))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	msg := payload["message"].(map[string]any)
	if _, hasNotif := msg["notification"]; hasNotif {
		t.Fatalf("vault_write FCM must be data-only: %s", string(raw))
	}
	data := msg["data"].(map[string]any)
	if data["kind"] != "vault_write" || data["event_id"] != "ev-vault-1" || data["gateway"] != "https://broker.example.com" || len(data) != 3 {
		t.Fatalf("unexpected vault_write data: %#v", data)
	}
	android := msg["android"].(map[string]any)
	if android["priority"] != "HIGH" {
		t.Fatalf("vault_write FCM must be high priority: %#v", android)
	}
	if _, hasNotif := android["notification"]; hasNotif {
		t.Fatalf("vault_write Android payload must be data-only: %#v", android)
	}
}
