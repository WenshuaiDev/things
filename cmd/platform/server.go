package main

import (
	"context"
	"net/http"
	"strings"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/infra/observability"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/middleware"
	"github.com/go-kratos/kratos/v3/transport"
	kgrpc "github.com/go-kratos/kratos/v3/transport/grpc"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type contextStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s contextStream) Context() context.Context { return s.ctx }

func requestContext(ctx context.Context) context.Context {
	tr, ok := transport.FromServerContext(ctx)
	if !ok {
		return ctx
	}
	header := func(name string) string {
		v := tr.RequestHeader().Get(name)
		if len(v) > 128 || strings.IndexFunc(v, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return ""
		}
		return v
	}
	ids := observability.IDs{Request: header("x-request-id"), Task: header("x-task-id"), RawRecord: header("x-raw-record-id")}
	if ids.Request == "" {
		ids.Request = uuid.NewString()
	}
	tr.ReplyHeader().Set("x-request-id", ids.Request)
	return observability.WithIDs(ctx, ids)
}

func apiServers(httpAddr, grpcAddr string, mount *registry.Registry, r *role, standalone bool) (*khttp.Server, *kgrpc.Server) {
	enter := func(ctx context.Context, op string) (context.Context, func(), error) {
		ctx = requestContext(ctx)
		if standalone && op != platformv1.OperationVersionServiceGetVersion {
			return ctx, nil, kerrors.NotFound("STANDALONE", "only build identity is available without PostgreSQL")
		}
		ctx, leave, err := r.admit(ctx)
		if err != nil {
			return ctx, nil, kerrors.ServiceUnavailable("ROLE_NOT_READY", "api is not ready")
		}
		index := r.index.Load()
		if index == nil {
			leave()
			return ctx, nil, kerrors.ServiceUnavailable("REGISTRY_NOT_READY", "waiting for registry")
		}
		if err := index.CheckRoute(op); err != nil {
			leave()
			return ctx, nil, err
		}
		return ctx, func() {
			observability.Logger(ctx, r.log).InfoContext(ctx, "request finished", "operation", op)
			leave()
		}, nil
	}
	guard := func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, in any) (any, error) {
			tr, ok := transport.FromServerContext(ctx)
			if !ok {
				return nil, kerrors.Forbidden("MISSING_OPERATION", "missing server transport")
			}
			ctx, leave, err := enter(ctx, tr.Operation())
			if err != nil {
				return nil, err
			}
			defer leave()
			return next(ctx, in)
		}
	}
	h := khttp.NewServer(khttp.Address(httpAddr), khttp.ResponseEncoder(encodeResponse), khttp.Middleware(guard))
	var builtins map[string]grpc.ServiceInfo
	isBuiltin := func(op string) bool {
		service, _, _ := strings.Cut(strings.TrimPrefix(op, "/"), "/")
		_, ok := builtins[service]
		return ok
	}
	g := kgrpc.NewServer(kgrpc.Address(grpcAddr), kgrpc.CustomHealth(), kgrpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		if isBuiltin(info.FullMethod) {
			return next(ctx, req)
		}
		ctx, leave, err := enter(ctx, info.FullMethod)
		if err != nil {
			return nil, err
		}
		defer leave()
		return next(ctx, req)
	}), kgrpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		if isBuiltin(info.FullMethod) {
			return next(srv, ss)
		}
		ctx, leave, err := enter(ss.Context(), info.FullMethod)
		if err != nil {
			return err
		}
		defer leave()
		return next(srv, contextStream{ss, ctx})
	}))
	r.grpcHealth = health.NewServer()
	r.syncHealthLocked()
	healthpb.RegisterHealthServer(g, r.grpcHealth)
	builtins = g.GetServiceInfo()
	only := ""
	if standalone {
		only = platformv1.VersionService_ServiceDesc.ServiceName
	}
	mount.Mount(h, g, only)
	return h, g
}

// The generated HTTP clients and OpenAPI use protobuf JSON names for application/json.
func encodeResponse(w http.ResponseWriter, r *http.Request, value any) error {
	message, ok := value.(proto.Message)
	codec, _ := khttp.CodecForRequest(r, "Accept")
	if !ok || codec.Name() != "json" {
		return khttp.DefaultResponseEncoder(w, r, value)
	}
	data, err := protojson.Marshal(message)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(data)
	return err
}
