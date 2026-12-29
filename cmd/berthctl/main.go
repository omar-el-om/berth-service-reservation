// Commande berthctl : client en ligne de commande pour essayer le service.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	berthv1 "github.com/omar-el-om/berth-service-reservation/gen/berth/v1"
)

const usage = `Utilisation : berthctl <commande> [options]

  berths                       liste les quais
  free    -berth 7 -days 3     créneaux libres d'un quai
  reserve -in 24h -for 8h      réserve le quai le mieux adapté (-berth pour choisir)
  cancel  -id <identifiant>    annule une réservation
  watch                        affiche les changements en direct

Variables : BERTH_ADDR (localhost:50051 par défaut), BERTH_TOKEN`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if s, ok := status.FromError(err); ok {
			err = fmt.Errorf("%s (%s)", s.Message(), s.Code())
		}
		fmt.Fprintln(os.Stderr, "Erreur :", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	berth := flags.Int64("berth", 0, "numéro du quai")
	days := flags.Int("days", 7, "nombre de jours")
	in := flags.Duration("in", 24*time.Hour, "arrivée dans")
	stay := flags.Duration("for", 8*time.Hour, "durée d'escale")
	id := flags.String("id", "", "identifiant de réservation")
	imo := flags.String("imo", "9074729", "numéro OMI du navire")
	name := flags.String("name", "Navire de test", "nom du navire")
	length := flags.Int("length", 180, "longueur en mètres")
	draft := flags.Int("draft", 9, "tirant d'eau en mètres")
	key := flags.String("key", rand.Text(), "clé d'idempotence")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}

	addr := os.Getenv("BERTH_ADDR")
	if addr == "" {
		addr = "localhost:50051"
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	client := berthv1.NewBerthServiceClient(conn)
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+os.Getenv("BERTH_TOKEN"))

	switch args[0] {
	case "berths":
		resp, err := client.ListBerths(ctx, &berthv1.ListBerthsRequest{})
		if err != nil {
			return err
		}
		for _, b := range resp.GetBerths() {
			fmt.Printf("%3d  %-14s %5.0f m  profondeur %4.1f m\n",
				b.GetId(), b.GetName(), float64(b.GetLengthCm())/100, float64(b.GetDepthCm())/100)
		}
	case "free":
		now := time.Now().Truncate(time.Hour)
		resp, err := client.GetAvailability(ctx, &berthv1.GetAvailabilityRequest{
			BerthId: *berth, Window: slot(now, now.AddDate(0, 0, *days))})
		if err != nil {
			return err
		}
		for _, s := range resp.GetFree() {
			fmt.Println(period(s))
		}
	case "reserve":
		start := time.Now().Add(*in).Truncate(time.Minute)
		r, err := client.Reserve(ctx, &berthv1.ReserveRequest{
			IdempotencyKey: *key, BerthId: *berth, Slot: slot(start, start.Add(*stay)),
			Ship: &berthv1.Ship{Imo: *imo, Name: *name,
				LengthCm: int32(*length * 100), DraftCm: int32(*draft * 100)}})
		if err != nil {
			return err
		}
		show(r)
	case "cancel":
		r, err := client.CancelReservation(ctx, &berthv1.CancelReservationRequest{Id: *id})
		if err != nil {
			return err
		}
		show(r)
	case "watch":
		stream, err := client.WatchReservations(ctx, &berthv1.WatchReservationsRequest{BerthId: *berth})
		if err != nil {
			return err
		}
		for {
			event, err := stream.Recv()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			show(event.GetReservation())
		}
	default:
		return errors.New(usage)
	}
	return nil
}

func slot(start, end time.Time) *berthv1.Slot {
	return &berthv1.Slot{Start: timestamppb.New(start), End: timestamppb.New(end)}
}

func period(s *berthv1.Slot) string {
	const layout = "02/01/2006 15:04"
	return s.GetStart().AsTime().Local().Format(layout) + " -> " +
		s.GetEnd().AsTime().Local().Format(layout)
}

func show(r *berthv1.Reservation) {
	state := "confirmée"
	if r.GetStatus() == berthv1.Status_STATUS_CANCELLED {
		state = "annulée"
	}
	fmt.Printf("%s  quai %d  %s  %s  %s\n",
		r.GetId(), r.GetBerthId(), period(r.GetSlot()), r.GetShip().GetName(), state)
}
