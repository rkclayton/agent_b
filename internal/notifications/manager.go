package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"harness/internal/broker"
	"harness/internal/events"
)

const retryDelay = 30 * time.Second

type doer interface {
	Do(*http.Request) (*http.Response, error)
}

type State struct {
	Configured bool   `json:"configured"`
	Host       string `json:"host,omitempty"`
	Desktop    bool   `json:"desktop"`
	Phone      string `json:"phone"`
}

type DesktopNotice struct{ Title, Body, ChatID, Link string }
type Desktop interface {
	Viewing(string) bool
	Select(string)
	Show(DesktopNotice) error
}

// Attending is the desktop's presence for one chat (item 344): its window is in
// front, unlocked, showing that chat and was used recently. A desktop that
// implements it keeps the phone quiet for that chat while it is true; it is read
// when an alert is due, so nothing suppressed is sent later.
type Attending interface {
	Attending(string) bool
}

// Alert is what a phone alert was for (item 344): its kind, chat, run and, for
// an approval, the call. A tapped phone asks for it to open the response.
type Alert struct {
	Kind   string `json:"kind"`
	ChatID string `json:"chat_id"`
	RunID  string `json:"run_id,omitempty"`
	CallID string `json:"call_id,omitempty"`
	At     string `json:"at"`
}

// alertMemory bounds the logical alerts remembered for de-duplication and the
// targets kept for taps.
const alertMemory = 256

type Phone interface {
	NotificationState() string
	Notify(context.Context, string, string, string, *broker.PushApproval) (string, error)
}

type ChatNoticeState struct {
	Notify          string
	LastUserMessage time.Time
}

type Manager struct {
	bus            *events.Bus
	client         doer
	label          func(string) string
	baseURL        string
	allowLocal     bool
	wait           func(context.Context, time.Duration) error
	desktop        Desktop
	phone          Phone
	desktopEnabled func(string) bool

	mu             sync.RWMutex
	webhook        *url.URL
	webhookContext context.Context
	webhookCancel  context.CancelFunc
	cancel         context.CancelFunc
	unsub          func()
	started        bool
	chatPolicy     bool
	chatStates     map[string]ChatNoticeState
	latestChat     string
	latestChatTime time.Time
	persistChat    func(string, string, time.Time) error

	// item 344: logical alerts already sent to the phone, oldest first, and the
	// last alert per chat for a tap to open.
	sentAlerts  map[string]bool
	sentOrder   []string
	alertTarget map[string]Alert

	away awayState // item 3cm
}

func (m *Manager) SetChannels(desktop Desktop, phone Phone, enabled func(string) bool) {
	m.mu.Lock()
	m.desktop, m.phone, m.desktopEnabled = desktop, phone, enabled
	m.mu.Unlock()
}
func (m *Manager) SetChatPolicy(states map[string]ChatNoticeState, persist func(string, string, time.Time) error) {
	m.mu.Lock()
	m.chatPolicy, m.chatStates, m.persistChat, m.latestChat, m.latestChatTime = true, states, persist, "", time.Time{}
	var latest time.Time
	for id, state := range states {
		if state.LastUserMessage.After(latest) {
			latest, m.latestChat = state.LastUserMessage, id
		}
	}
	m.latestChatTime = latest
	m.mu.Unlock()
}
func (m *Manager) SetChatMode(id, mode string) error {
	if mode != "auto" && mode != "on" && mode != "off" {
		return errors.New("notify must be auto, on, or off")
	}
	m.mu.RLock()
	persist := m.persistChat
	m.mu.RUnlock()
	if persist == nil {
		return errors.New("chat notification storage is unavailable")
	}
	if err := persist(id, mode, time.Time{}); err != nil {
		return err
	}
	m.mu.Lock()
	state := m.chatStates[id]
	state.Notify = mode
	m.chatStates[id] = state
	m.mu.Unlock()
	return nil
}
func (m *Manager) SetViewing(session string) {
	m.mu.Lock()
	desktop := m.desktop
	m.away.viewing = session
	m.mu.Unlock()
	if desktop != nil {
		desktop.Select(session)
	}
	m.look()
}
func New(bus *events.Bus, label func(string) string, baseURL string) *Manager {
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errors.New("redirects are refused")
		},
	}
	return &Manager{
		bus: bus, client: client, label: label, baseURL: strings.TrimRight(baseURL, "/"),
		wait: func(ctx context.Context, delay time.Duration) error {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
}

func (m *Manager) Configure(raw string) error {
	value := strings.TrimSpace(raw)
	if value == "" {
		m.mu.Lock()
		if m.webhookCancel != nil {
			m.webhookCancel()
		}
		m.webhook = nil
		m.webhookContext, m.webhookCancel = nil, nil
		m.mu.Unlock()
		return nil
	}
	endpoint, err := parseWebhook(value, m.allowLocal)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.webhookCancel != nil {
		m.webhookCancel()
	}
	m.webhook = endpoint
	m.webhookContext, m.webhookCancel = context.WithCancel(context.Background())
	m.mu.Unlock()
	return nil
}

// ConfigureLoopbackFixture is the executable acceptance seam. Normal
// configuration still accepts only Discord HTTPS webhook URLs; this method is
// intentionally limited to an HTTP loopback receiver supplied by the harness.
func (m *Manager) ConfigureLoopbackFixture(raw string) error {
	endpoint, err := parseWebhook(strings.TrimSpace(raw), true)
	if err != nil || endpoint.Scheme != "http" || !net.ParseIP(endpoint.Hostname()).IsLoopback() {
		return errors.New("notification fixture must be one HTTP loopback URL")
	}
	m.mu.Lock()
	if m.webhookCancel != nil {
		m.webhookCancel()
	}
	m.webhook = endpoint
	m.webhookContext, m.webhookCancel = context.WithCancel(context.Background())
	m.mu.Unlock()
	return nil
}

func (m *Manager) Validate(raw string) error {
	_, err := parseWebhook(strings.TrimSpace(raw), m.allowLocal)
	return err
}

func (m *Manager) State() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	enabled := false
	if m.desktopEnabled != nil {
		enabled = m.desktopEnabled("")
	}
	state := State{Desktop: enabled, Phone: "not paired"}
	if m.phone != nil {
		state.Phone = m.phone.NotificationState()
	}
	if m.webhook == nil {
		return state
	}
	state.Configured, state.Host = true, m.webhook.Hostname()
	return state
}

func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	workerContext, cancel := context.WithCancel(ctx)
	stream := m.bus.Listen(workerContext, "notifications")
	m.started, m.unsub, m.cancel = true, nil, cancel
	m.mu.Unlock()
	m.startAway(workerContext)
	jobs := make(chan events.Event, 128)
	go func() {
		defer close(jobs)
		for {
			select {
			case <-workerContext.Done():
				return
			case event, ok := <-stream:
				if !ok {
					return
				}
				m.observe(event)
				data, _ := event.Data.(map[string]any)
				if event.Type == events.ApprovalDecided {
					callID, _ := data["call_id"].(string)
					m.answered(event.SessionID, callID)
				}
				if data["notification_suppressed"] == true || !notifiable(event.Type) {
					continue
				}
				select {
				case jobs <- event:
				case <-workerContext.Done():
					return
				}
			}
		}
	}()
	go func() {
		for event := range jobs {
			m.deliverEvent(workerContext, event)
		}
	}()
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	if m.unsub != nil {
		m.unsub()
	}
	m.cancel, m.unsub, m.started = nil, nil, false
	m.mu.Unlock()
}

func (m *Manager) SendTest(ctx context.Context, way string) (map[string]string, error) {
	m.mu.RLock()
	desktop, phone, enabled, webhook := m.desktop, m.phone, m.desktopEnabled, m.webhook != nil
	m.mu.RUnlock()
	desktopOn := enabled != nil && enabled("")
	answers := map[string]string{}
	if (way == "" || way == "desktop") && desktopOn && desktop != nil {
		if err := desktop.Show(DesktopNotice{Title: "agent_b", Body: "Test notification", Link: m.baseURL}); err != nil {
			answers["desktop"] = "refused"
		} else {
			answers["desktop"] = "shown"
		}
	}
	if (way == "" || way == "discord") && webhook {
		if err := m.deliver(ctx, "test", "agent_b test notification.\nThe harness sent this from Settings without starting a run.\n"+m.baseURL); err != nil {
			answers["webhook"] = "refused"
		} else {
			answers["webhook"] = "accepted"
		}
	}
	if (way == "" || way == "phone") && phone != nil {
		answer, err := phone.Notify(ctx, "run_stopped", "", "agent_b test notification", nil)
		if err != nil {
			answer = "refused"
		}
		if answer == "" {
			answer = phone.NotificationState()
		}
		answers["phone"] = answer
	}
	return answers, nil
}

func (m *Manager) deliverEvent(ctx context.Context, event events.Event) {
	if !m.shouldNotify(event) {
		return
	}
	m.mu.RLock()
	desktop, phone, enabled, webhook := m.desktop, m.phone, m.desktopEnabled, m.webhook != nil
	m.mu.RUnlock()
	data, _ := event.Data.(map[string]any)
	desktopOn := enabled != nil && enabled(notificationGroup(event.Type, data))
	notice := humanNotice(data, event.Type)
	title := "chat"
	if job, ok := data["scheduled_job"].(string); ok && strings.TrimSpace(job) != "" {
		title = strings.TrimSpace(job)
	} else if m.label != nil {
		if value := strings.TrimSpace(m.label(event.SessionID)); value != "" {
			title = value
		}
	}
	identity := cardIdentity(data)
	if identity != "" {
		title = identity + " · " + title
	}
	body := notice.Happened
	if notice.HarnessAction != "" {
		body += "\n" + notice.HarnessAction
	}
	if lines := strings.Split(body, "\n"); len(lines) > 2 {
		body = strings.Join(lines[:2], "\n")
	}
	link := m.baseURL + "/chat?session=" + url.QueryEscape(event.SessionID)
	if desktopOn && desktop != nil && !desktop.Viewing(event.SessionID) {
		_ = desktop.Show(DesktopNotice{Title: title, Body: body, ChatID: event.SessionID, Link: link})
	}
	if webhook {
		_ = m.deliver(ctx, event.Type, m.message(event))
	}
	if phone == nil {
		return
	}
	inSight := m.look()[event.SessionID] && event.SessionID != ""
	// a run that ended in front of the person needs no alert; one that waits on them may
	// still be unanswered when they leave
	if (!inSight || event.Type == events.ApprovalRequired) && m.phoneAlertDue(event, data) {
		alert := heldAlert{kind: pushKind(event.Type), chatID: event.SessionID, runID: event.RunID, line: cardLine(event.Type, data), about: body, inSight: inSight}
		alert.identity = identity
		alert.callID, _ = data["call_id"].(string)
		alert.approval = pushApproval(event.Type, data)
		if job, _ := data["scheduled_job"].(string); strings.TrimSpace(job) != "" {
			// a scheduled job names itself and never its report (item 2zc)
			alert.line, alert.about = events.HumanNoticeFor(events.ScheduledFinished, map[string]any{"scheduled_job": job, "reason": data["reason"]}).Happened, ""
		}
		m.hold(ctx, alert)
	}
}

// phoneAlertDue lets one logical alert through once (item 344): a retry or a
// repeated event for the same approval or the same run's end is not a second alert.
func (m *Manager) phoneAlertDue(event events.Event, data map[string]any) bool {
	kind := pushKind(event.Type)
	callID, _ := data["call_id"].(string)
	key := kind + "\x00" + event.SessionID + "\x00" + event.RunID
	if kind == "approval_required" {
		key += "\x00" + callID
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sentAlerts == nil {
		m.sentAlerts, m.alertTarget = map[string]bool{}, map[string]Alert{}
	}
	if m.sentAlerts[key] {
		return false
	}
	m.sentAlerts[key] = true
	m.sentOrder = append(m.sentOrder, key)
	if len(m.sentOrder) > alertMemory {
		delete(m.sentAlerts, m.sentOrder[0])
		m.sentOrder = m.sentOrder[1:]
	}
	if event.SessionID != "" {
		if _, known := m.alertTarget[event.SessionID]; !known && len(m.alertTarget) >= alertMemory {
			for id := range m.alertTarget {
				delete(m.alertTarget, id)
				break
			}
		}
		m.alertTarget[event.SessionID] = Alert{Kind: kind, ChatID: event.SessionID, RunID: event.RunID, CallID: callID, At: event.TS}
	}
	return true
}

// AlertTarget is the last phone alert sent for a chat, for a tap to open the
// response that raised it (item 344).
func (m *Manager) AlertTarget(chatID string) (Alert, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	alert, ok := m.alertTarget[chatID]
	return alert, ok
}

func (m *Manager) observe(event events.Event) {
	if event.Type != events.MessageAppended || event.SessionID == "" {
		return
	}
	data, _ := event.Data.(map[string]any)
	encoded, _ := json.Marshal(data["message"])
	var message events.Message
	if json.Unmarshal(encoded, &message) != nil || message.Role != "user" {
		return
	}
	when, err := time.Parse(time.RFC3339Nano, event.TS)
	if err != nil {
		return
	}
	m.mu.RLock()
	persist := m.persistChat
	current := m.chatStates[event.SessionID].LastUserMessage
	m.mu.RUnlock()
	if when.Before(current) {
		return
	}
	if persist != nil && persist(event.SessionID, "", when) != nil {
		return
	}
	m.mu.Lock()
	state := m.chatStates[event.SessionID]
	if state.Notify == "" {
		state.Notify = "auto"
	}
	state.LastUserMessage = when
	m.chatStates[event.SessionID] = state
	if !when.Before(m.latestChatTime) {
		m.latestChat, m.latestChatTime = event.SessionID, when
	}
	m.mu.Unlock()
}

func (m *Manager) shouldNotify(event events.Event) bool {
	data, _ := event.Data.(map[string]any)
	job, _ := data["scheduled_job"].(string)
	if event.SessionID == "" || strings.TrimSpace(job) != "" {
		return true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.chatPolicy {
		return true
	}
	switch m.chatStates[event.SessionID].Notify {
	case "on":
		return true
	case "off":
		return false
	default:
		return event.SessionID == m.latestChat
	}
}

func notificationGroup(eventType string, data map[string]any) string {
	if job, _ := data["scheduled_job"].(string); strings.TrimSpace(job) != "" {
		return "scheduled"
	}
	if eventType == events.ApprovalRequired {
		return "needs_you"
	}
	return "finished"
}

func pushKind(eventType string) string {
	if eventType == events.ApprovalRequired {
		return "approval_required"
	}
	return "run_stopped"
}

func (m *Manager) deliver(ctx context.Context, eventType, message string) error {
	m.mu.RLock()
	endpoint, configuredContext := m.webhook, m.webhookContext
	m.mu.RUnlock()
	if endpoint == nil || configuredContext == nil {
		return errors.New("webhook is not configured")
	}
	deliveryContext, cancel := context.WithCancel(ctx)
	stopCancel := context.AfterFunc(configuredContext, cancel)
	defer func() { stopCancel(); cancel() }()
	err := m.post(deliveryContext, endpoint, message)
	if err == nil {
		return nil
	}
	if waitErr := m.wait(deliveryContext, retryDelay); waitErr != nil {
		return waitErr
	}
	err = m.post(deliveryContext, endpoint, message)
	if err == nil {
		return nil
	}
	safe := safeFailure(err)
	m.bus.Publish(events.New(events.NotificationFailed, "", "", map[string]any{
		"sink": "discord", "event_type": eventType, "attempts": 2,
		"message": "Discord notification failed after one retry: " + safe + "; check Settings > Notifications and the webhook destination",
	}))
	return fmt.Errorf("Discord notification failed after one retry: %s", safe)
}

func (m *Manager) post(ctx context.Context, endpoint *url.URL, message string) error {
	payload := struct {
		Content         string `json:"content"`
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}{Content: message}
	payload.AllowedMentions.Parse = []string{}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("could not prepare the webhook request")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := m.client.Do(request)
	if err != nil {
		return errors.New("the webhook host could not be reached")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("the webhook returned HTTP %d", response.StatusCode)
	}
	return nil
}

func (m *Manager) message(event events.Event) string {
	data, _ := event.Data.(map[string]any)
	notice := humanNotice(data, event.Type)
	label := "chat"
	if m.label != nil {
		if value := strings.TrimSpace(m.label(event.SessionID)); value != "" {
			label = value
		}
	}
	identity := cardIdentity(data)
	if identity == "" {
		identity = "agent_b"
	}
	parts := []string{identity + " · " + label, notice.Happened}
	if notice.HarnessAction != "" {
		parts = append(parts, notice.HarnessAction)
	}
	if notice.Question != "" {
		parts = append(parts, notice.Question)
	}
	if len(notice.Actions) > 0 {
		parts = append(parts, "Choices: "+strings.Join(notice.Actions, " / "))
	}
	link := m.baseURL
	if event.SessionID != "" {
		link += "/chat?session=" + url.QueryEscape(event.SessionID)
	}
	parts = append(parts, link)
	return strings.Join(parts, "\n")
}

func humanNotice(data map[string]any, eventType string) events.HumanNotice {
	if raw, ok := data["human"]; ok {
		encoded, _ := json.Marshal(raw)
		var notice events.HumanNotice
		if json.Unmarshal(encoded, &notice) == nil && notice.Happened != "" {
			return notice
		}
	}
	return events.HumanNoticeFor(eventType, data)
}

func notifiable(eventType string) bool {
	switch eventType {
	case events.ApprovalRequired, events.RunStopped, events.ScheduledFinished:
		return true
	default:
		return false
	}
}

func parseWebhook(raw string, allowLocal bool) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("Discord URL must be one HTTPS webhook URL without credentials, query, or fragment")
	}
	host := strings.ToLower(endpoint.Hostname())
	if allowLocal && endpoint.Scheme == "http" && (host == "localhost" || net.ParseIP(host).IsLoopback()) {
		return endpoint, nil
	}
	if endpoint.Scheme != "https" || !(host == "discord.com" || host == "canary.discord.com" || host == "ptb.discord.com") || !strings.HasPrefix(endpoint.EscapedPath(), "/api/webhooks/") {
		return nil, errors.New("Discord URL must be an https://discord.com/api/webhooks/... endpoint")
	}
	return endpoint, nil
}

func safeFailure(err error) string {
	if err == nil {
		return "unknown failure"
	}
	return strings.TrimSpace(err.Error())
}

// DeliverForTest runs one event through the delivery path, as the bus worker
// does; for tests in other packages.
func DeliverForTest(m *Manager, event events.Event) { m.deliverEvent(context.Background(), event) }
