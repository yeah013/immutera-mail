package jmap

import (
	"testing"
	"time"
)

func TestExpandTemplate(t *testing.T) {
	tmpl := "http://engine.local/jmap/download/{blobId}/{name}?type={type}&account={missing}"
	got, err := expandTemplate(tmpl, map[string]string{
		"accountId": "acc-1",
		"blobId":    "blob-1",
		"name":      "季度 清单.xlsx",
		"type":      "application/pdf",
	})
	if err != nil {
		t.Fatalf("expandTemplate: %v", err)
	}
	want := "http://engine.local/jmap/download/blob-1/%E5%AD%A3%E5%BA%A6%20%E6%B8%85%E5%8D%95.xlsx?type=application%2Fpdf"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestExpandTemplateRejectsResidualPathVar(t *testing.T) {
	if _, err := expandTemplate("http://e/{unknown}/x", map[string]string{"blobId": "b"}); err == nil {
		t.Fatal("residual placeholder in path should fail")
	}
}

func TestClientsShareTransport(t *testing.T) {
	c := New("http://e")
	u := NewUser("http://e", "a@b.c", "pw")
	a := NewAdmin("http://e", "acc")
	if c.HTTP.Transport != sharedTransport || u.HTTP.Transport != sharedTransport || a.HTTP.Transport != sharedTransport {
		t.Fatal("all JMAP clients should reuse sharedTransport")
	}
	if c.HTTP.Timeout != 6*time.Second || u.HTTP.Timeout != 12*time.Second || a.HTTP.Timeout != 10*time.Second {
		t.Fatal("client timeouts changed unexpectedly")
	}
}

func TestBodyStructureWithAttachments(t *testing.T) {
	bs := bodyStructure([]Attachment{
		{BlobID: "blob-1", Name: "报价单.pdf", Type: "application/pdf"},
		{BlobID: "blob-2", Name: "未命名.bin"},
	})
	if bs["type"] != "multipart/mixed" {
		t.Fatalf("type = %v", bs["type"])
	}
	parts, _ := bs["subParts"].([]any)
	if len(parts) != 3 {
		t.Fatalf("subParts = %d, want 3", len(parts))
	}
	head := parts[0].(map[string]any)
	if head["partId"] != "body" || head["type"] != "text/plain" {
		t.Fatalf("正文分片不符: %v", head)
	}
	if _, has := head["charset"]; has {
		t.Fatalf("partId 分片不应带 charset（字符集由 bodyValues 指定）: %v", head)
	}
	att := parts[1].(map[string]any)
	if att["blobId"] != "blob-1" || att["name"] != "报价单.pdf" || att["disposition"] != "attachment" || att["type"] != "application/pdf" {
		t.Fatalf("附件分片不符: %v", att)
	}
	if fallback := parts[2].(map[string]any); fallback["type"] != "application/octet-stream" {
		t.Fatalf("缺省类型未兜底: %v", fallback)
	}
}

func TestDraftEmailLayout(t *testing.T) {
	m := &MailService{User: &User{Address: "alice@example.com"}}
	plain := m.draftEmail("mbox-drafts", Outgoing{To: []string{"bob@example.com"}, Subject: "无附件", Text: "正文"})
	if _, ok := plain["bodyStructure"]; ok {
		t.Fatal("无附件时不应带 bodyStructure")
	}
	if _, ok := plain["textBody"]; !ok {
		t.Fatal("无附件时应保留 textBody")
	}
	withAtt := m.draftEmail("mbox-drafts", Outgoing{
		To: []string{"bob@example.com"}, Cc: []string{"carol@example.com"}, Subject: "带附件", Text: "正文",
		Attachments: []Attachment{{BlobID: "blob-9", Name: "a.txt", Type: "text/plain"}},
	})
	if _, ok := withAtt["textBody"]; ok {
		t.Fatal("带附件时 textBody 应移除，改由 bodyStructure 描述")
	}
	if _, ok := withAtt["bodyStructure"]; !ok {
		t.Fatal("带附件时应写 bodyStructure")
	}
	mb := withAtt["mailboxIds"].(map[string]any)
	if mb["mbox-drafts"] != true {
		t.Fatalf("mailboxIds = %v", mb)
	}
	kw := withAtt["keywords"].(map[string]any)
	if kw["$draft"] != true {
		t.Fatalf("keywords = %v", kw)
	}
	if _, ok := withAtt["cc"]; !ok {
		t.Fatal("应写入 cc")
	}
}

func TestToSummaryDraftFlag(t *testing.T) {
	draft := toSummary(map[string]any{"id": "m-1", "subject": "草稿", "keywords": map[string]any{"$draft": true}})
	if !draft.Draft {
		t.Fatal("$draft 关键字应映射为 Draft=true")
	}
	normal := toSummary(map[string]any{"id": "m-2", "subject": "普通", "keywords": map[string]any{"$seen": true}})
	if normal.Draft {
		t.Fatal("普通邮件 Draft 应为 false")
	}
}
