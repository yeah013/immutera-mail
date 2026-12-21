package jmap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ArchiveSnapshot 是归档采集一封邮件所需的元数据与正文文本，不包含附件二进制。
type ArchiveSnapshot struct {
	ID            string
	ThreadID      string
	BlobID        string
	MessageID     string
	Subject       string
	From          []Address
	Sender        []Address
	To            []Address
	Cc            []Address
	ReceivedAt    string
	SentAt        string
	Size          int64
	HasAttachment bool
	Keywords      map[string]bool
	MailboxIDs    map[string]bool
	Attachments   []string
	TextBody      string
	HTMLBody      string
	Draft         bool
}

// GetArchiveSnapshot 读取一封邮件的原始 blob 标识、信封字段、关键词与正文文本。
// 调用方随后可用 FetchRawMessage 下载完整 RFC822 原文。
func (m *MailService) GetArchiveSnapshot(ctx context.Context, id string) (*ArchiveSnapshot, error) {
	args, err := m.call(ctx, "Email/get", map[string]any{
		"ids": []string{id},
		"properties": []string{
			"id", "threadId", "blobId", "messageId", "subject", "sender", "from", "to", "cc",
			"receivedAt", "sentAt", "size", "hasAttachment", "keywords", "mailboxIds",
			"textBody", "htmlBody", "bodyValues", "attachments",
		},
		"fetchTextBodyValues": true,
		"fetchHTMLBodyValues": true,
		"maxBodyValueBytes":   512 << 10,
	})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return nil, ErrNotFoundOnEngine
	}
	o, ok := list[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: malformed archive email", ErrBadPayload)
	}
	snap := &ArchiveSnapshot{
		ID:            str(o["id"]),
		ThreadID:      str(o["threadId"]),
		BlobID:        str(o["blobId"]),
		Subject:       str(o["subject"]),
		From:          parseAddrs(o["from"]),
		Sender:        parseAddrs(o["sender"]),
		To:            parseAddrs(o["to"]),
		Cc:            parseAddrs(o["cc"]),
		ReceivedAt:    str(o["receivedAt"]),
		SentAt:        str(o["sentAt"]),
		Size:          int64(fnum(o["size"])),
		HasAttachment: o["hasAttachment"] == true,
		TextBody:      bodyText(o, "textBody"),
		HTMLBody:      bodyText(o, "htmlBody"),
	}
	if ids, ok := o["messageId"].([]any); ok && len(ids) > 0 {
		snap.MessageID = str(ids[0])
	}
	if kw, ok := o["keywords"].(map[string]any); ok {
		snap.Keywords = make(map[string]bool, len(kw))
		for k, v := range kw {
			if b, ok := v.(bool); ok && b {
				snap.Keywords[k] = true
			}
		}
	}
	if ids, ok := o["mailboxIds"].(map[string]any); ok {
		snap.MailboxIDs = make(map[string]bool, len(ids))
		for k, v := range ids {
			if b, ok := v.(bool); ok && b {
				snap.MailboxIDs[k] = true
			}
		}
	}
	if atts, ok := o["attachments"].([]any); ok {
		for _, a := range atts {
			if am, ok := a.(map[string]any); ok {
				if name := str(am["name"]); name != "" {
					snap.Attachments = append(snap.Attachments, name)
				}
			}
		}
	}
	snap.Draft = snap.Keywords["$draft"]
	return snap, nil
}

// FetchRawMessage 通过 JMAP blob 下载端点取回完整 RFC822 原文，并限制最大体积。
func (m *MailService) FetchRawMessage(ctx context.Context, blobID string, maxBytes int64) ([]byte, error) {
	if blobID == "" {
		return nil, fmt.Errorf("%w: message has no blobId", ErrBadPayload)
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	resp, err := m.DownloadBlob(ctx, blobID, "archive.eml", "message/rfc822")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrMailAuth
	case http.StatusNotFound:
		return nil, ErrNotFoundOnEngine
	default:
		return nil, fmt.Errorf("%w: raw download returned %d", ErrRejected, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read raw message: %v", ErrUnreachable, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, errors.New("原始邮件超过归档单封上限")
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty raw message", ErrBadPayload)
	}
	return raw, nil
}
