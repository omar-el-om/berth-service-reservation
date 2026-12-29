// Package grpcapi traduit entre gRPC et les règles métier.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	berthv1 "github.com/omar-el-om/berth-service-reservation/gen/berth/v1"
	"github.com/omar-el-om/berth-service-reservation/internal/booking"
	"github.com/omar-el-om/berth-service-reservation/internal/telemetry"
)

type Server struct {
	berthv1.UnimplementedBerthServiceServer
	service *booking.Service
	hub     *Hub
	metrics *telemetry.Metrics
	log     *slog.Logger
}

func NewServer(s *booking.Service, hub *Hub, m *telemetry.Metrics, log *slog.Logger) *Server {
	return &Server{service: s, hub: hub, metrics: m, log: log}
}

func (s *Server) ListBerths(ctx context.Context, req *berthv1.ListBerthsRequest) (
	*berthv1.ListBerthsResponse, error) {
	berths, err := s.service.Berths(ctx, req.GetMinLengthCm(), req.GetMinDepthCm())
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	out := &berthv1.ListBerthsResponse{}
	for _, b := range berths {
		out.Berths = append(out.Berths, &berthv1.Berth{
			Id: b.ID, Name: b.Name, LengthCm: b.LengthCM, DepthCm: b.DepthCM})
	}
	return out, nil
}

func (s *Server) GetAvailability(ctx context.Context, req *berthv1.GetAvailabilityRequest) (
	*berthv1.GetAvailabilityResponse, error) {
	window, err := toSlot("window", req.GetWindow())
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	free, err := s.service.Availability(ctx, req.GetBerthId(), window)
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	out := &berthv1.GetAvailabilityResponse{}
	for _, slot := range free {
		out.Free = append(out.Free, fromSlot(slot))
	}
	return out, nil
}

func (s *Server) Reserve(ctx context.Context, req *berthv1.ReserveRequest) (
	*berthv1.Reservation, error) {
	slot, err := toSlot("slot", req.GetSlot())
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	ship := req.GetShip()
	r, err := s.service.Reserve(ctx, booking.Request{
		Client:         clientFrom(ctx),
		IdempotencyKey: req.GetIdempotencyKey(),
		BerthID:        req.GetBerthId(),
		Ship: booking.Ship{IMO: ship.GetImo(), Name: ship.GetName(),
			LengthCM: ship.GetLengthCm(), DraftCM: ship.GetDraftCm()},
		Slot: slot,
	})
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	return fromReservation(r), nil
}

func (s *Server) GetReservation(ctx context.Context, req *berthv1.GetReservationRequest) (
	*berthv1.Reservation, error) {
	r, err := s.service.Get(ctx, clientFrom(ctx), req.GetId())
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	return fromReservation(r), nil
}

func (s *Server) CancelReservation(ctx context.Context, req *berthv1.CancelReservationRequest) (
	*berthv1.Reservation, error) {
	r, err := s.service.Cancel(ctx, clientFrom(ctx), req.GetId())
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	return fromReservation(r), nil
}

func (s *Server) WatchReservations(req *berthv1.WatchReservationsRequest,
	stream berthv1.BerthService_WatchReservationsServer) error {
	sub := s.hub.subscribe(req.GetBerthId())
	defer s.hub.unsubscribe(sub)
	s.metrics.Watchers.Inc()
	defer s.metrics.Watchers.Dec()
	// Envoie les en-têtes tout de suite : le client sait que l'écoute a commencé.
	if err := stream.SendHeader(nil); err != nil {
		return err
	}
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case event, open := <-sub.events:
			if !open {
				return status.Error(codes.Unavailable,
					"flux interrompu : relisez les disponibilités puis reconnectez-vous")
			}
			if err := stream.Send(&berthv1.ReservationEvent{
				Reservation:  fromReservation(event.Reservation),
				BerthVersion: event.BerthVersion,
			}); err != nil {
				return err
			}
		}
	}
}

// fail associe chaque erreur métier à un code gRPC. Les erreurs inattendues
// sont écrites dans les journaux, jamais envoyées au client.
func (s *Server) fail(ctx context.Context, err error) error {
	var validation *booking.ValidationError
	switch {
	case errors.As(err, &validation):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, booking.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, booking.ErrSlotTaken), errors.Is(err, booking.ErrNoBerthAvailable):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, booking.ErrShipTooLarge):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, booking.ErrIdempotencyMismatch):
		return status.Error(codes.AlreadyExists, err.Error())
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	}
	s.log.ErrorContext(ctx, "erreur inattendue", "error", err)
	return status.Error(codes.Internal, "erreur interne")
}

func toSlot(field string, slot *berthv1.Slot) (booking.Slot, error) {
	if slot.GetStart().CheckValid() != nil || slot.GetEnd().CheckValid() != nil {
		return booking.Slot{}, &booking.ValidationError{Field: field, Reason: "début et fin obligatoires"}
	}
	return booking.Slot{Start: slot.GetStart().AsTime(), End: slot.GetEnd().AsTime()}, nil
}

func fromSlot(s booking.Slot) *berthv1.Slot {
	return &berthv1.Slot{Start: timestamppb.New(s.Start), End: timestamppb.New(s.End)}
}

func fromReservation(r booking.Reservation) *berthv1.Reservation {
	st := berthv1.Status_STATUS_CONFIRMED
	if r.Status == booking.Cancelled {
		st = berthv1.Status_STATUS_CANCELLED
	}
	return &berthv1.Reservation{
		Id: r.ID, BerthId: r.BerthID, Slot: fromSlot(r.Slot), Status: st,
		Ship: &berthv1.Ship{Imo: r.Ship.IMO, Name: r.Ship.Name,
			LengthCm: r.Ship.LengthCM, DraftCm: r.Ship.DraftCM},
		CreatedAt: timestamppb.New(r.CreatedAt),
	}
}
