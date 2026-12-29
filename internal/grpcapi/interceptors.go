package grpcapi

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/omar-el-om/berth-service-reservation/internal/telemetry"
)

type clientKey struct{}

func clientFrom(ctx context.Context) string {
	name, _ := ctx.Value(clientKey{}).(string)
	return name
}

type Limiter interface {
	Allow(ctx context.Context, name string) (bool, error)
}

// Guard regroupe ce qui s'applique à chaque appel : mesure, reprise après
// panique, authentification et limite de débit.
type Guard struct {
	Tokens  map[string]string
	Limiter Limiter
	Metrics *telemetry.Metrics
	Log     *slog.Logger
}

// Les contrôles de santé de Kubernetes n'ont pas de jeton.
func isPublic(method string) bool {
	return strings.HasPrefix(method, "/grpc.health.v1.Health/")
}

func (g *Guard) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo,
	next grpc.UnaryHandler) (resp any, err error) {
	defer g.observe(ctx, info.FullMethod, time.Now(), &err)
	defer g.recover(ctx, info.FullMethod, &err)
	if ctx, err = g.admit(ctx, info.FullMethod); err != nil {
		return nil, err
	}
	return next(ctx, req)
}

type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedStream) Context() context.Context { return w.ctx }

func (g *Guard) Stream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo,
	next grpc.StreamHandler) (err error) {
	// La durée d'un flux n'est pas une latence : on ne la mesure pas.
	defer g.recover(stream.Context(), info.FullMethod, &err)
	ctx, err := g.admit(stream.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return next(srv, &wrappedStream{stream, ctx})
}

func (g *Guard) admit(ctx context.Context, method string) (context.Context, error) {
	if isPublic(method) {
		return ctx, nil
	}
	name, ok := g.authenticate(ctx)
	if !ok {
		return ctx, status.Error(codes.Unauthenticated, "jeton absent ou incorrect")
	}
	allowed, err := g.Limiter.Allow(ctx, name)
	if err != nil {
		// Redis en panne : on accepte. Le port doit continuer à fonctionner.
		g.Log.WarnContext(ctx, "limite de débit indisponible", "error", err)
	} else if !allowed {
		return ctx, status.Error(codes.ResourceExhausted, "trop de demandes, ralentissez")
	}
	return context.WithValue(ctx, clientKey{}, name), nil
}

func (g *Guard) authenticate(ctx context.Context) (string, bool) {
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get("authorization")
	if len(values) != 1 {
		return "", false
	}
	given, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok {
		return "", false
	}
	found := ""
	for token, name := range g.Tokens {
		// Comparaison à durée constante, sur tous les jetons.
		if subtle.ConstantTimeCompare([]byte(token), []byte(given)) == 1 {
			found = name
		}
	}
	return found, found != ""
}

func (g *Guard) recover(ctx context.Context, method string, err *error) {
	if p := recover(); p != nil {
		g.Log.ErrorContext(ctx, "panique", "method", method, "panic", fmt.Sprint(p),
			"stack", string(debug.Stack()))
		*err = status.Error(codes.Internal, "erreur interne")
	}
}

func (g *Guard) observe(ctx context.Context, method string, start time.Time, err *error) {
	if isPublic(method) {
		return
	}
	code := status.Code(*err)
	name := method[strings.LastIndex(method, "/")+1:]
	g.Metrics.Requests.WithLabelValues(name, code.String()).Observe(time.Since(start).Seconds())
	level := slog.LevelDebug
	if code == codes.Internal || code == codes.Unknown {
		level = slog.LevelError
	}
	g.Log.Log(ctx, level, "appel", "method", name, "code", code.String(),
		"ms", time.Since(start).Milliseconds())
}
