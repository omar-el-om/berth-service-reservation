package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/omar-el-om/berth-service-reservation/internal/booking"
)

// Listen transmet les événements jusqu'à l'annulation du contexte. Après une
// coupure, onGap est appelé : des événements ont pu être manqués.
func Listen(ctx context.Context, url string, log *slog.Logger,
	onEvent func(context.Context, booking.Event), onGap func()) {
	for ctx.Err() == nil {
		err := listenOnce(ctx, url, log, onEvent)
		if ctx.Err() != nil {
			return
		}
		log.Warn("écoute des événements interrompue, reconnexion", "error", err)
		onGap()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func listenOnce(ctx context.Context, url string, log *slog.Logger,
	onEvent func(context.Context, booking.Event)) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+channel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return fmt.Errorf("attente: %w", err)
		}
		var event booking.Event
		if err := json.Unmarshal([]byte(n.Payload), &event); err != nil {
			log.Error("événement illisible", "error", err)
			continue
		}
		onEvent(ctx, event)
	}
}
