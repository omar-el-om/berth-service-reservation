package grpcapi

import (
	"sync"

	"github.com/omar-el-om/berth-service-reservation/internal/booking"
)

const subscriberBuffer = 64

// Hub distribue les événements aux clients connectés à cette instance.
type Hub struct {
	mu   sync.Mutex
	subs map[*subscription]struct{}
}

type subscription struct {
	berthID int64
	events  chan booking.Event
}

func NewHub() *Hub { return &Hub{subs: map[*subscription]struct{}{}} }

func (h *Hub) subscribe(berthID int64) *subscription {
	sub := &subscription{berthID: berthID, events: make(chan booking.Event, subscriberBuffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[sub] = struct{}{}
	return sub
}

func (h *Hub) unsubscribe(sub *subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(sub)
}

// Publish n'attend jamais. Un client trop lent est déconnecté : il ne doit ni
// bloquer les autres, ni recevoir une suite d'événements incomplète.
func (h *Hub) Publish(event booking.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if sub.berthID != 0 && sub.berthID != event.Reservation.BerthID {
			continue
		}
		select {
		case sub.events <- event:
		default:
			h.drop(sub)
		}
	}
}

// DisconnectAll ferme tous les flux. Les clients se reconnectent et relisent
// l'état : à utiliser quand des événements ont pu être perdus.
func (h *Hub) DisconnectAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		h.drop(sub)
	}
}

func (h *Hub) drop(sub *subscription) {
	if _, ok := h.subs[sub]; ok {
		delete(h.subs, sub)
		close(sub.events)
	}
}
