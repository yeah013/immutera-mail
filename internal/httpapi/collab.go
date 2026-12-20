// 通讯录与日历接口：通过引擎的 JMAP Contacts / Calendars 能力读写，
// 与 CardDAV / CalDAV 共享同一份数据，前端无需直连引擎。
package httpapi

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"gitee.com/l-zhiyuan/immutera-mail/internal/jmap"
)

type contactReq struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone"`
	Org   string `json:"org"`
	Note  string `json:"note"`
}

func (in *contactReq) normalize() (jmap.ContactInput, string) {
	out := jmap.ContactInput{
		Name:  strings.TrimSpace(in.Name),
		Email: strings.TrimSpace(in.Email),
		Phone: strings.TrimSpace(in.Phone),
		Org:   strings.TrimSpace(in.Org),
		Note:  strings.TrimSpace(in.Note),
	}
	if out.Name == "" && out.Email == "" {
		return out, "请至少填写姓名或邮箱"
	}
	if utf8.RuneCountInString(out.Name) > 120 {
		return out, "姓名不能超过 120 个字符"
	}
	if utf8.RuneCountInString(out.Email) > 254 {
		return out, "邮箱地址不能超过 254 个字符"
	}
	if out.Email != "" && (!strings.Contains(out.Email, "@") || strings.ContainsAny(out.Email, "\r\n")) {
		return out, "邮箱地址格式不正确"
	}
	if utf8.RuneCountInString(out.Phone) > 40 {
		return out, "电话不能超过 40 个字符"
	}
	if utf8.RuneCountInString(out.Org) > 160 {
		return out, "公司不能超过 160 个字符"
	}
	if utf8.RuneCountInString(out.Note) > 2000 {
		return out, "备注不能超过 2000 个字符"
	}
	return out, ""
}

func validRemoteID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && len(id) <= 128 && !strings.ContainsAny(id, "/\\ \t\r\n")
}

func (s *Server) handleContactList(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	items, err := svc.Contacts(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleContactCreate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	var req contactReq
	if !decodeJSON(w, r, &req) {
		return
	}
	in, msg := req.normalize()
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	item, err := svc.CreateContact(r.Context(), in)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": item})
}

func (s *Server) handleContactUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少联系人或标识不合法")
		return
	}
	var req contactReq
	if !decodeJSON(w, r, &req) {
		return
	}
	in, msg := req.normalize()
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	item, err := svc.UpdateContact(r.Context(), id, in)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleContactDelete(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少联系人或标识不合法")
		return
	}
	if err := svc.DestroyContact(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

type eventReq struct {
	Title       string `json:"title"`
	Start       string `json:"start"`
	End         string `json:"end"`
	TimeZone    string `json:"time_zone"`
	Description string `json:"description"`
	Location    string `json:"location"`
}

func parseLocalDT(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (in *eventReq) normalize() (jmap.CalendarEventInput, string) {
	out := jmap.CalendarEventInput{
		Title:       strings.TrimSpace(in.Title),
		Start:       strings.TrimSpace(in.Start),
		End:         strings.TrimSpace(in.End),
		TimeZone:    strings.TrimSpace(in.TimeZone),
		Description: strings.TrimSpace(in.Description),
		Location:    strings.TrimSpace(in.Location),
	}
	if out.TimeZone == "" {
		out.TimeZone = "Asia/Shanghai"
	}
	if out.Title == "" {
		return out, "请填写日程标题"
	}
	if utf8.RuneCountInString(out.Title) > 200 {
		return out, "日程标题不能超过 200 个字符"
	}
	if utf8.RuneCountInString(out.TimeZone) > 64 {
		return out, "时区标识不合法"
	}
	loc, err := time.LoadLocation(out.TimeZone)
	if err != nil {
		return out, "时区标识不合法"
	}
	start, ok := parseLocalDT(out.Start, loc)
	if !ok {
		return out, "开始时间格式不正确"
	}
	if out.End != "" {
		end, ok := parseLocalDT(out.End, loc)
		if !ok {
			return out, "结束时间格式不正确"
		}
		if !end.After(start) {
			return out, "结束时间必须晚于开始时间"
		}
		if end.Sub(start) > 30*24*time.Hour {
			return out, "单个日程不能超过 30 天"
		}
	}
	if utf8.RuneCountInString(out.Description) > 4000 {
		return out, "日程备注不能超过 4000 个字符"
	}
	if utf8.RuneCountInString(out.Location) > 200 {
		return out, "地点不能超过 200 个字符"
	}
	return out, ""
}

func (s *Server) handleCalendarList(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	items, err := svc.Events(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleCalendarCreate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	var req eventReq
	if !decodeJSON(w, r, &req) {
		return
	}
	in, msg := req.normalize()
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	item, err := svc.CreateEvent(r.Context(), in)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": item})
}

func (s *Server) handleCalendarUpdate(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少日程或标识不合法")
		return
	}
	var req eventReq
	if !decodeJSON(w, r, &req) {
		return
	}
	in, msg := req.normalize()
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "INVALID_FIELD", msg)
		return
	}
	item, err := svc.UpdateEvent(r.Context(), id, in)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleCalendarDelete(w http.ResponseWriter, r *http.Request, actor string) {
	acc, ok := s.openMailbox(w, r, actor)
	if !ok {
		return
	}
	svc := acc.svc
	id := strings.TrimSpace(r.PathValue("id"))
	if !validRemoteID(id) {
		writeErr(w, http.StatusBadRequest, "MISSING_ID", "缺少日程或标识不合法")
		return
	}
	if err := svc.DestroyEvent(r.Context(), id); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}
