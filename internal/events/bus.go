package events

import (
	"context"
	"log"
	"sync"
)

type Bus struct {
	mu            sync.Mutex
	publishMu     sync.Mutex
	seq           int64
	subscribers   map[int]chan Event
	dropped       map[int]chan struct{}
	listenerNames map[int]string
	listenerMatch map[int]func(Event) bool
	listenerOffer map[int]func(Event) bool
	next          int
	sink          func(Event) error
	durableSink   func(Event) (LogCursor, error)
	afterAppend   func(Event, LogCursor)
	appendError   func(Event, error)
	transientSink func(Event)
	// the run's time buckets have to be ON the run.stopped event,
	// because the wire is what the client, the journal and the telemetry receiver
	// all read. The enricher runs before the sink, so the fields are in the
	// journal too and not only in the live stream.
	enrich func(*Event)
	// the flight recorder sees every event in order on the publisher's
	// goroutine, so it cannot be dropped the way a slow channel subscriber is. It
	// must not publish and must cost the same however much it has stored.
	observe func(Event)
}

// SetObserver installs the flight recorder's hook.
func (b *Bus) SetObserver(observe func(Event)) { b.mu.Lock(); b.observe = observe; b.mu.Unlock() }

func NewBus() *Bus {
	return &Bus{subscribers: map[int]chan Event{}, dropped: map[int]chan struct{}{}, listenerNames: map[int]string{}, listenerMatch: map[int]func(Event) bool{}}
}
func (b *Bus) SetSink(sink func(Event) error) { b.mu.Lock(); b.sink = sink; b.mu.Unlock() }
func (b *Bus) SetDurableSink(sink func(Event) (LogCursor, error), appended func(Event, LogCursor), failed func(Event, error)) {
	b.mu.Lock()
	b.durableSink, b.afterAppend, b.appendError = sink, appended, failed
	b.mu.Unlock()
}

// SetEnricher installs a hook that may add fields to an event before it is
// sequenced, written or delivered. It sees every event; it must not block.
func (b *Bus) SetEnricher(enrich func(*Event)) {
	b.mu.Lock()
	b.enrich = enrich
	b.mu.Unlock()
}

func (b *Bus) Publish(event Event) Event {
	published, _ := b.PublishWithError(event)
	return published
}

// PublishWithError reports a journal failure to callers that must preserve the
// source until the event is durable.
func (b *Bus) PublishWithError(event Event) (Event, error) {
	b.publishMu.Lock()
	published, dropped, err := b.publish(event, true)
	b.publishMu.Unlock()
	for _, subscriber := range dropped {
		if subscriber.name != "" {
			log.Printf("event listener %q dropped: queue overflow; resubscribing", subscriber.name)
		}
		b.Publish(New(SubscriberDropped, "", "", map[string]any{"subscriber_id": subscriber.id, "reason": "overflow", "action": "resubscribe"}))
	}
	if published.Type == RunStarted || published.Type == RunQueued {
		clock := New(ToolProgress, published.SessionID, published.RunID, map[string]any{"run_started": true})
		clock.TS = published.TS
		b.PublishTransient(clock)
	} else if published.Type == ToolCallEvent {
		data, _ := published.Data.(map[string]any)
		progress := New(ToolProgress, published.SessionID, published.RunID, map[string]any{"tool_started": true, "args": data["args"]})
		progress.TS = published.TS
		b.PublishTransient(progress)
	}
	return published, err
}
func (b *Bus) SetTransientSink(sink func(Event)) { b.mu.Lock(); b.transientSink = sink; b.mu.Unlock() }

// PublishTransient delivers replace-in-place progress without journaling it.
func (b *Bus) PublishTransient(event Event) Event {
	b.publishMu.Lock()
	published, dropped, _ := b.publish(event, false)
	b.publishMu.Unlock()
	b.mu.Lock()
	sink := b.transientSink
	b.mu.Unlock()
	if sink != nil {
		sink(published)
	}
	for _, subscriber := range dropped {
		if subscriber.name != "" {
			log.Printf("event listener %q dropped: queue overflow; resubscribing", subscriber.name)
		}
		b.Publish(New(SubscriberDropped, "", "", map[string]any{"subscriber_id": subscriber.id, "reason": "overflow", "action": "resubscribe"}))
	}
	return published
}

type droppedSubscriber struct {
	id   int
	name string
}

func (b *Bus) publish(event Event, writeSink bool) (Event, []droppedSubscriber, error) {
	b.mu.Lock()
	enrich := b.enrich
	b.mu.Unlock()
	if enrich != nil {
		enrich(&event)
	}
	b.mu.Lock()
	b.seq++
	event.Seq = b.seq
	if event.TS == "" {
		event = New(event.Type, event.SessionID, event.RunID, event.Data)
		event.Seq = b.seq
	}
	type subscriber struct {
		id int
		ch chan Event
	}
	subscribers := make([]subscriber, 0, len(b.subscribers))
	for id, ch := range b.subscribers {
		if match := b.listenerMatch[id]; match != nil && !match(event) {
			continue
		}
		subscribers = append(subscribers, subscriber{id, ch})
	}
	sink, durableSink, afterAppend, appendError, observe := b.sink, b.durableSink, b.afterAppend, b.appendError, b.observe
	b.mu.Unlock()
	if observe != nil {
		observe(event)
	}
	var sinkErr error
	var cursor LogCursor
	if writeSink && sink != nil {
		sinkErr = sink(event)
	} else if writeSink && durableSink != nil {
		cursor, sinkErr = durableSink(event)
	}
	if sinkErr == nil && event.SessionID != "" && cursor.Offset > 0 && afterAppend != nil {
		afterAppend(event, cursor)
	} else if sinkErr != nil && appendError != nil {
		appendError(event, sinkErr)
	}
	dropped := make([]droppedSubscriber, 0)
	for _, subscriber := range subscribers {
		b.mu.Lock()
		current, ok := b.subscribers[subscriber.id]
		if !ok || current != subscriber.ch {
			b.mu.Unlock()
			continue
		}
		accepted := false
		if offer := b.listenerOffer[subscriber.id]; offer != nil {
			accepted = offer(event)
		} else {
			select {
			case current <- event:
				accepted = true
			default:
			}
		}
		if !accepted {
			delete(b.subscribers, subscriber.id)
			drop := b.dropped[subscriber.id]
			delete(b.dropped, subscriber.id)
			close(current)
			if drop != nil {
				close(drop)
			}
			dropped = append(dropped, droppedSubscriber{id: subscriber.id, name: b.listenerNames[subscriber.id]})
			delete(b.listenerNames, subscriber.id)
			delete(b.listenerMatch, subscriber.id)
			delete(b.listenerOffer, subscriber.id)
		}
		b.mu.Unlock()
	}
	if sinkErr != nil {
		message := sinkErr.Error()
		if event.Type == RunStopped {
			message = "outcome not saved: " + message
		}
		_, errorDrops, _ := b.publish(New(Error, event.SessionID, event.RunID, map[string]any{"where": "event_log", "message": message, "lost_event_type": event.Type}), false)
		dropped = append(dropped, errorDrops...)
	}
	return event, dropped, sinkErr
}
func (b *Bus) Subscribe() (chan Event, func()) {
	ch, _, unsubscribe := b.subscribe("", nil)
	return ch, unsubscribe
}

func (b *Bus) subscribe(name string, match func(Event) bool) (chan Event, <-chan struct{}, func()) {
	return b.subscribeTo(name, match, nil)
}

// OfferMatchingUntilDrop delivers matching events after the durable append, to
// a listener with its own bounded queue. Neither callback may wait for a reader
// or call the bus. Returning false from offer signals overflow.
func (b *Bus) OfferMatchingUntilDrop(name string, match, offer func(Event) bool) (<-chan struct{}, func()) {
	_, dropped, cancel := b.subscribeTo(name, match, offer)
	return dropped, cancel
}

func (b *Bus) subscribeTo(name string, match, offer func(Event) bool) (chan Event, <-chan struct{}, func()) {
	b.mu.Lock()
	id := b.next
	b.next++
	var ch chan Event
	if offer == nil {
		ch = make(chan Event, 128)
	} else {
		ch = make(chan Event)
		if b.listenerOffer == nil {
			b.listenerOffer = map[int]func(Event) bool{}
		}
		b.listenerOffer[id] = offer
	}
	dropped := make(chan struct{})
	b.subscribers[id] = ch
	b.dropped[id] = dropped
	b.listenerNames[id] = name
	if match != nil {
		b.listenerMatch[id] = match
	}
	b.mu.Unlock()
	var once sync.Once
	return ch, dropped, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subscribers, id)
			delete(b.dropped, id)
			delete(b.listenerNames, id)
			delete(b.listenerMatch, id)
			delete(b.listenerOffer, id)
			b.mu.Unlock()
		})
	}
}

// Listen keeps a named process listener subscribed. If its fixed 128-event bus
// queue overflows, queued events are abandoned and a fresh subscription is made;
// events are never replayed or reordered.
func (b *Bus) Listen(ctx context.Context, name string) <-chan Event {
	out, _ := b.ListenWithDone(ctx, name)
	return out
}

func (b *Bus) ListenWithDone(ctx context.Context, name string) (<-chan Event, <-chan struct{}) {
	out := make(chan Event, 128)
	done := make(chan struct{})
	in, dropped, unsubscribe := b.subscribe(name, nil)
	go func() {
		defer close(out)
		defer close(done)
		for {
			for {
				select {
				case <-ctx.Done():
					unsubscribe()
					return
				case <-dropped:
					unsubscribe()
					goto resubscribe
				case event, ok := <-in:
					if !ok {
						unsubscribe()
						goto resubscribe
					}
					select {
					case out <- event:
					case <-dropped:
						unsubscribe()
						goto resubscribe
					case <-ctx.Done():
						unsubscribe()
						return
					}
				}
			}
		resubscribe:
			if ctx.Err() != nil {
				return
			}
			in, dropped, unsubscribe = b.subscribe(name, nil)
			if ctx.Err() != nil {
				unsubscribe()
				return
			}
		}
	}()
	return out, done
}

// ListenUntilDrop is for a listener that must know its queue overflowed: what it
// holds is no longer whole. The caller subscribes again and sends a fresh state.
func (b *Bus) ListenUntilDrop(name string) (chan Event, <-chan struct{}, func()) {
	return b.subscribe(name, nil)
}

// ListenMatchingUntilDrop filters events before they reach the bounded queue.
// The predicate runs on the publisher's goroutine and must never block or publish.
func (b *Bus) ListenMatchingUntilDrop(name string, match func(Event) bool) (<-chan Event, <-chan struct{}, func()) {
	return b.subscribe(name, match)
}

func (b *Bus) SubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers)
}
