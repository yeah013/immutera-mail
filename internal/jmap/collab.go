package jmap

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	capContacts  = "urn:ietf:params:jmap:contacts"
	capCalendars = "urn:ietf:params:jmap:calendars"
)

// Contact 是通讯录卡片在控制面里的扁平静态视图。
type Contact struct {
	ID    string `json:"id"`
	UID   string `json:"uid,omitempty"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"`
	Org   string `json:"org,omitempty"`
	Note  string `json:"note,omitempty"`
}

// ContactInput 是新建或修改联系人的入参。
type ContactInput struct {
	Name  string
	Email string
	Phone string
	Org   string
	Note  string
}

func parseContact(o map[string]any) Contact {
	c := Contact{ID: str(o["id"]), UID: str(o["uid"])}
	if nm, ok := o["name"].(map[string]any); ok {
		c.Name = str(nm["full"])
	}
	if emails, ok := o["emails"].(map[string]any); ok {
		keys := sortedKeys(emails)
		if len(keys) > 0 {
			if em, ok := emails[keys[0]].(map[string]any); ok {
				c.Email = str(em["address"])
			}
		}
	}
	if phones, ok := o["phones"].(map[string]any); ok {
		keys := sortedKeys(phones)
		if len(keys) > 0 {
			if ph, ok := phones[keys[0]].(map[string]any); ok {
				c.Phone = str(ph["number"])
			}
		}
	}
	if orgs, ok := o["organizations"].(map[string]any); ok {
		keys := sortedKeys(orgs)
		if len(keys) > 0 {
			if org, ok := orgs[keys[0]].(map[string]any); ok {
				c.Org = str(org["name"])
			}
		}
	}
	if notes, ok := o["notes"].(map[string]any); ok {
		keys := sortedKeys(notes)
		if len(keys) > 0 {
			if n, ok := notes[keys[0]].(map[string]any); ok {
				c.Note = str(n["note"])
			}
		}
	}
	return c
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Contacts 列出通讯录卡片，可按姓名、邮箱、电话、公司或备注做本地过滤。
func (m *MailService) Contacts(ctx context.Context, query string) ([]Contact, error) {
	args, err := m.call(ctx, "ContactCard/get", map[string]any{"ids": nil})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]Contact, 0, len(list))
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		c := parseContact(o)
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{c.Name, c.Email, c.Phone, c.Org, c.Note}, "\n"))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Email < out[j].Email
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (m *MailService) defaultAddressBookID(ctx context.Context) (string, error) {
	args, err := m.call(ctx, "AddressBook/get", map[string]any{"ids": nil})
	if err != nil {
		return "", err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return "", fmt.Errorf("%w: no address book", ErrRejected)
	}
	first := ""
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := str(o["id"])
		if first == "" {
			first = id
		}
		if o["isDefault"] == true {
			return id, nil
		}
	}
	return first, nil
}

func contactCardFields(in ContactInput) map[string]any {
	card := map[string]any{
		"@type": "Card",
		"kind":  "individual",
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(in.Email)
	}
	if name != "" {
		card["name"] = map[string]any{"full": name}
	}
	if v := strings.TrimSpace(in.Email); v != "" {
		card["emails"] = map[string]any{
			"e1": map[string]any{"@type": "EmailAddress", "address": v},
		}
	}
	if v := strings.TrimSpace(in.Phone); v != "" {
		card["phones"] = map[string]any{
			"p1": map[string]any{"@type": "Phone", "number": v},
		}
	}
	if v := strings.TrimSpace(in.Org); v != "" {
		card["organizations"] = map[string]any{
			"o1": map[string]any{"@type": "Organization", "name": v},
		}
	}
	if v := strings.TrimSpace(in.Note); v != "" {
		card["notes"] = map[string]any{
			"n1": map[string]any{"@type": "Note", "note": v},
		}
	}
	return card
}

func (m *MailService) contactByID(ctx context.Context, id string) (*Contact, error) {
	args, err := m.call(ctx, "ContactCard/get", map[string]any{"ids": []string{id}})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return nil, ErrNotFoundOnEngine
	}
	o, ok := list[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: malformed contact", ErrBadPayload)
	}
	c := parseContact(o)
	return &c, nil
}

// CreateContact 新建联系人卡片并返回保存后的对象。
func (m *MailService) CreateContact(ctx context.Context, in ContactInput) (*Contact, error) {
	bookID, err := m.defaultAddressBookID(ctx)
	if err != nil {
		return nil, err
	}
	card := contactCardFields(in)
	card["addressBookIds"] = map[string]any{bookID: true}
	args, err := m.call(ctx, "ContactCard/set", map[string]any{
		"create": map[string]any{"new": card},
	})
	if err != nil {
		return nil, err
	}
	created, _ := args["created"].(map[string]any)
	obj, _ := created["new"].(map[string]any)
	id := str(obj["id"])
	if id == "" {
		if notCreated, ok := args["notCreated"].(map[string]any); ok {
			return nil, fmt.Errorf("%w: contact create rejected: %v", ErrRejected, notCreated["new"])
		}
		return nil, fmt.Errorf("%w: contact create returned no id", ErrBadPayload)
	}
	return m.contactByID(ctx, id)
}

// UpdateContact 更新联系人卡片；空字段传 null 清空。
func (m *MailService) UpdateContact(ctx context.Context, id string, in ContactInput) (*Contact, error) {
	patch := contactCardFields(in)
	// 除 name 之外的空字段显式置空，避免旧值残留。
	for _, key := range []string{"emails", "phones", "organizations", "notes"} {
		if _, ok := patch[key]; !ok {
			patch[key] = nil
		}
	}
	args, err := m.call(ctx, "ContactCard/set", map[string]any{
		"update": map[string]any{id: patch},
	})
	if err != nil {
		return nil, err
	}
	if nu, ok := args["notUpdated"].(map[string]any); ok && len(nu) > 0 {
		detail := nu[id]
		if m, ok := detail.(map[string]any); ok && str(m["type"]) == "notFound" {
			return nil, ErrNotFoundOnEngine
		}
		return nil, fmt.Errorf("%w: contact update rejected: %v", ErrRejected, detail)
	}
	return m.contactByID(ctx, id)
}

// DestroyContact 删除联系人卡片。
func (m *MailService) DestroyContact(ctx context.Context, id string) error {
	args, err := m.call(ctx, "ContactCard/set", map[string]any{"destroy": []string{id}})
	if err != nil {
		return err
	}
	if nd, ok := args["notDestroyed"].(map[string]any); ok && len(nd) > 0 {
		if m, ok := nd[id].(map[string]any); ok && str(m["type"]) == "notFound" {
			return ErrNotFoundOnEngine
		}
		return fmt.Errorf("%w: contact destroy rejected: %v", ErrRejected, nd[id])
	}
	return nil
}

// CalendarEvent 是日历事件的扁平视图；时间使用事件所在时区的本地时间。
type CalendarEvent struct {
	ID          string `json:"id"`
	UID         string `json:"uid,omitempty"`
	Title       string `json:"title"`
	Start       string `json:"start"`
	End         string `json:"end,omitempty"`
	Duration    string `json:"duration"`
	DurationMin int    `json:"duration_minutes"`
	TimeZone    string `json:"time_zone"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	CalendarID  string `json:"calendar_id,omitempty"`
}

// CalendarEventInput 是新建或修改日程的入参。
type CalendarEventInput struct {
	Title       string
	Start       string
	End         string
	TimeZone    string
	Description string
	Location    string
}

func parseEvent(o map[string]any) CalendarEvent {
	e := CalendarEvent{
		ID:          str(o["id"]),
		UID:         str(o["uid"]),
		Title:       str(o["title"]),
		Start:       str(o["start"]),
		Duration:    str(o["duration"]),
		TimeZone:    str(o["timeZone"]),
		Description: str(o["description"]),
	}
	if cids, ok := o["calendarIds"].(map[string]any); ok {
		keys := sortedKeys(cids)
		if len(keys) > 0 {
			e.CalendarID = keys[0]
		}
	}
	if locs, ok := o["locations"].(map[string]any); ok {
		keys := sortedKeys(locs)
		if len(keys) > 0 {
			if lm, ok := locs[keys[0]].(map[string]any); ok {
				e.Location = str(lm["name"])
			}
		}
	}
	if e.TimeZone == "" {
		e.TimeZone = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(e.TimeZone)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	startLayout := "2006-01-02T15:04:05"
	if len(e.Start) == 16 {
		startLayout = "2006-01-02T15:04"
	}
	if st, err := time.ParseInLocation(startLayout, e.Start, loc); err == nil {
		if d, ok := parseISODuration(e.Duration); ok {
			e.DurationMin = int(d.Minutes())
			e.End = st.Add(d).Format("2006-01-02T15:04:05")
		}
	}
	return e
}

func parseISODuration(s string) (time.Duration, bool) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if !strings.HasPrefix(s, "PT") || len(s) <= 2 {
		return 0, false
	}
	var total time.Duration
	num := ""
	got := false
	for _, r := range s[2:] {
		if (r >= '0' && r <= '9') || r == '.' {
			num += string(r)
			continue
		}
		if num == "" {
			return 0, false
		}
		var f float64
		if _, err := fmt.Sscanf(num, "%f", &f); err != nil {
			return 0, false
		}
		switch r {
		case 'H':
			total += time.Duration(f * float64(time.Hour))
		case 'M':
			total += time.Duration(f * float64(time.Minute))
		case 'S':
			total += time.Duration(f * float64(time.Second))
		default:
			return 0, false
		}
		got = true
		num = ""
	}
	if !got || num != "" {
		return 0, false
	}
	return total, true
}

func formatISODuration(d time.Duration) string {
	if d < time.Minute {
		d = time.Minute
	}
	d = d.Round(time.Minute)
	h := int(d / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	if h > 0 && m > 0 {
		return fmt.Sprintf("PT%dH%dM", h, m)
	}
	if h > 0 {
		return fmt.Sprintf("PT%dH", h)
	}
	return fmt.Sprintf("PT%dM", m)
}

func parseLocalDateTime(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: invalid datetime %q", ErrBadPayload, s)
}

// CalendarID 取默认日历 id，无默认日历时取第一个日历。
func (m *MailService) CalendarID(ctx context.Context) (string, error) {
	args, err := m.call(ctx, "Calendar/get", map[string]any{"ids": nil})
	if err != nil {
		return "", err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return "", fmt.Errorf("%w: no calendar", ErrRejected)
	}
	first := ""
	for _, item := range list {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := str(o["id"])
		if first == "" {
			first = id
		}
		if o["isDefault"] == true {
			return id, nil
		}
	}
	return first, nil
}

func (m *MailService) eventByID(ctx context.Context, id string) (*CalendarEvent, error) {
	args, err := m.call(ctx, "CalendarEvent/get", map[string]any{"ids": []string{id}})
	if err != nil {
		return nil, err
	}
	list, _ := args["list"].([]any)
	if len(list) == 0 {
		return nil, ErrNotFoundOnEngine
	}
	o, ok := list[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: malformed calendar event", ErrBadPayload)
	}
	e := parseEvent(o)
	return &e, nil
}

// Events 列出日历事件，按开始时间升序。
func (m *MailService) Events(ctx context.Context) ([]CalendarEvent, error) {
	args, err := m.call(ctx, "CalendarEvent/query", map[string]any{
		"sort":  []any{map[string]any{"property": "start", "isAscending": true}},
		"limit": 500,
	})
	if err != nil {
		return nil, err
	}
	raw, _ := args["ids"].([]any)
	ids := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			ids = append(ids, s)
		}
	}
	if len(ids) == 0 {
		return []CalendarEvent{}, nil
	}
	got, err := m.call(ctx, "CalendarEvent/get", map[string]any{"ids": ids})
	if err != nil {
		return nil, err
	}
	list, _ := got["list"].([]any)
	out := make([]CalendarEvent, 0, len(list))
	for _, item := range list {
		if o, ok := item.(map[string]any); ok {
			out = append(out, parseEvent(o))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

func buildEventFields(in CalendarEventInput) (map[string]any, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrBadPayload)
	}
	tz := strings.TrimSpace(in.TimeZone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid time zone %q", ErrBadPayload, tz)
	}
	start, err := parseLocalDateTime(in.Start, loc)
	if err != nil {
		return nil, err
	}
	end := start.Add(time.Hour)
	if strings.TrimSpace(in.End) != "" {
		endParsed, err := parseLocalDateTime(in.End, loc)
		if err != nil {
			return nil, err
		}
		if !endParsed.After(start) {
			return nil, fmt.Errorf("%w: end must be after start", ErrBadPayload)
		}
		end = endParsed
	}
	fields := map[string]any{
		"@type":           "Event",
		"title":           title,
		"start":           start.Format("2006-01-02T15:04:05"),
		"duration":        formatISODuration(end.Sub(start)),
		"timeZone":        tz,
		"showWithoutTime": false,
	}
	if v := strings.TrimSpace(in.Description); v != "" {
		fields["description"] = v
	}
	if v := strings.TrimSpace(in.Location); v != "" {
		fields["locations"] = map[string]any{
			"loc1": map[string]any{"@type": "Location", "name": v},
		}
	}
	return fields, nil
}

// CreateEvent 新建日历事件并返回保存后的对象。
func (m *MailService) CreateEvent(ctx context.Context, in CalendarEventInput) (*CalendarEvent, error) {
	fields, err := buildEventFields(in)
	if err != nil {
		return nil, err
	}
	calID, err := m.CalendarID(ctx)
	if err != nil {
		return nil, err
	}
	fields["calendarIds"] = map[string]any{calID: true}
	fields["uid"] = fmt.Sprintf("immutera-%d", time.Now().UnixNano())
	args, err := m.call(ctx, "CalendarEvent/set", map[string]any{
		"create": map[string]any{"new": fields},
	})
	if err != nil {
		return nil, err
	}
	created, _ := args["created"].(map[string]any)
	obj, _ := created["new"].(map[string]any)
	id := str(obj["id"])
	if id == "" {
		if nc, ok := args["notCreated"].(map[string]any); ok {
			return nil, fmt.Errorf("%w: event create rejected: %v", ErrRejected, nc["new"])
		}
		return nil, fmt.Errorf("%w: event create returned no id", ErrBadPayload)
	}
	return m.eventByID(ctx, id)
}

// UpdateEvent 修改日历事件；标题/时间必填，地点与描述清空时显式置空。
func (m *MailService) UpdateEvent(ctx context.Context, id string, in CalendarEventInput) (*CalendarEvent, error) {
	fields, err := buildEventFields(in)
	if err != nil {
		return nil, err
	}
	delete(fields, "@type")
	if _, ok := fields["description"]; !ok {
		fields["description"] = nil
	}
	if _, ok := fields["locations"]; !ok {
		fields["locations"] = nil
	}
	args, err := m.call(ctx, "CalendarEvent/set", map[string]any{
		"update": map[string]any{id: fields},
	})
	if err != nil {
		return nil, err
	}
	if nu, ok := args["notUpdated"].(map[string]any); ok && len(nu) > 0 {
		if em, ok := nu[id].(map[string]any); ok && str(em["type"]) == "notFound" {
			return nil, ErrNotFoundOnEngine
		}
		return nil, fmt.Errorf("%w: event update rejected: %v", ErrRejected, nu[id])
	}
	return m.eventByID(ctx, id)
}

// DestroyEvent 删除日历事件。
func (m *MailService) DestroyEvent(ctx context.Context, id string) error {
	args, err := m.call(ctx, "CalendarEvent/set", map[string]any{"destroy": []string{id}})
	if err != nil {
		return err
	}
	if nd, ok := args["notDestroyed"].(map[string]any); ok && len(nd) > 0 {
		if em, ok := nd[id].(map[string]any); ok && str(em["type"]) == "notFound" {
			return ErrNotFoundOnEngine
		}
		return fmt.Errorf("%w: event destroy rejected: %v", ErrRejected, nd[id])
	}
	return nil
}
