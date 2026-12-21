package archive

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Memory 是内存归档实现，用于单元测试与无 PostgreSQL 的开发模式。
type Memory struct {
	mu       sync.RWMutex
	nextID   int64
	records  map[string]Record
	byEngine map[string]string
	settings map[string]Settings
}

func NewMemory() *Memory {
	return &Memory{records: map[string]Record{}, byEngine: map[string]string{}, settings: map[string]Settings{}}
}

func (m *Memory) Backend() string { return "memory" }

func engineKey(account, engineMessageID string) string {
	return strings.ToLower(strings.TrimSpace(account)) + "\x00" + engineMessageID
}

func (m *Memory) Ingest(_ context.Context, rec Record) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := engineKey(rec.Account, rec.EngineMessageID)
	if _, ok := m.byEngine[key]; ok {
		return false, nil
	}
	m.nextID++
	rec.ID = "arc-" + strconv.FormatInt(m.nextID, 10)
	if rec.ArchivedAt.IsZero() {
		rec.ArchivedAt = time.Now().UTC()
	}
	m.records[rec.ID] = rec
	m.byEngine[key] = rec.ID
	return true, nil
}

func (m *Memory) Exists(_ context.Context, account, engineMessageID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.byEngine[engineKey(account, engineMessageID)]
	return ok, nil
}

func (m *Memory) Search(_ context.Context, f Filter) (SearchResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(f.Query)))
	from := strings.ToLower(strings.TrimSpace(f.From))
	to := strings.ToLower(strings.TrimSpace(f.To))
	out := make([]Record, 0)
	for _, rec := range m.records {
		if f.TenantID != "" && rec.TenantID != f.TenantID {
			continue
		}
		if f.Account != "" && !strings.EqualFold(rec.Account, f.Account) {
			continue
		}
		if f.Direction != "" && rec.Direction != f.Direction {
			continue
		}
		if f.LegalHold != nil && rec.LegalHold != *f.LegalHold {
			continue
		}
		if f.HasAttachment != nil && rec.HasAttachment != *f.HasAttachment {
			continue
		}
		if f.Since != nil && rec.ReceivedAt.Before(*f.Since) {
			continue
		}
		if f.Until != nil && !rec.ReceivedAt.Before(*f.Until) {
			continue
		}
		if from != "" && !containsAny(strings.ToLower(strings.Join(rec.From, " ")), from) {
			continue
		}
		if to != "" && !containsAny(strings.ToLower(strings.Join(rec.To, " ")+" "+strings.Join(rec.Cc, " ")), to) {
			continue
		}
		search := strings.ToLower(rec.SearchText)
		ok := true
		for _, term := range terms {
			if !strings.Contains(search, term) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		cp := rec
		cp.BodyText = ""
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ReceivedAt.Equal(out[j].ReceivedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].ReceivedAt.After(out[j].ReceivedAt)
	})
	total := len(out)
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	start := f.Offset
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	return SearchResult{Items: out[start:end], Total: total}, nil
}

func containsAny(s, sub string) bool { return strings.Contains(s, sub) }

func (m *Memory) Get(_ context.Context, id string) (Record, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[id]
	return rec, ok, nil
}

func (m *Memory) SetLegalHold(_ context.Context, id string, hold bool) (Record, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[id]
	if !ok {
		return Record{}, false, nil
	}
	rec.LegalHold = hold
	m.records[id] = rec
	return rec, true, nil
}

func (m *Memory) Stats(_ context.Context, tenantID string) (Stats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var st Stats
	accounts := map[string]bool{}
	for _, rec := range m.records {
		if tenantID != "" && rec.TenantID != tenantID {
			continue
		}
		st.Messages++
		st.RawBytes += rec.RawSize
		accounts[rec.Account] = true
		if rec.LegalHold {
			st.LegalHoldCount++
		}
		if st.Earliest.IsZero() || rec.ReceivedAt.Before(st.Earliest) {
			st.Earliest = rec.ReceivedAt
		}
		if rec.ReceivedAt.After(st.Latest) {
			st.Latest = rec.ReceivedAt
		}
	}
	st.Accounts = len(accounts)
	return st, nil
}

func (m *Memory) GetSettings(_ context.Context, tenantID string, defaultYears int) (Settings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if st, ok := m.settings[tenantID]; ok {
		return st, nil
	}
	if defaultYears <= 0 {
		defaultYears = 5
	}
	return Settings{TenantID: tenantID, RetentionYears: defaultYears}, nil
}

func (m *Memory) SetSettings(_ context.Context, st Settings) (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st.UpdatedAt = time.Now().UTC()
	m.settings[st.TenantID] = st
	return st, nil
}

func (m *Memory) PurgeExpired(_ context.Context, tenantID string, cutoff time.Time) (int, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	deleted := 0
	touched := map[string]bool{}
	for id, rec := range m.records {
		if rec.TenantID != tenantID || rec.LegalHold {
			continue
		}
		if rec.ReceivedAt.Before(cutoff) {
			touched[rec.RawKey] = true
			delete(m.records, id)
			delete(m.byEngine, engineKey(rec.Account, rec.EngineMessageID))
			deleted++
		}
	}
	if len(touched) == 0 {
		return 0, nil, nil
	}
	stillUsed := map[string]bool{}
	for _, rec := range m.records {
		stillUsed[rec.RawKey] = true
	}
	var orphan []string
	for key := range touched {
		if key != "" && !stillUsed[key] {
			orphan = append(orphan, key)
		}
	}
	return deleted, orphan, nil
}
