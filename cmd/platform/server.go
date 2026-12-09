package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	stdhttp "net/http"
	"os"
	"strings"

	"github.com/go-kratos/kratos/v3"
	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/middleware"
	"github.com/go-kratos/kratos/v3/transport"
	"github.com/go-kratos/kratos/v3/transport/grpc"
	"github.com/go-kratos/kratos/v3/transport/http"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

func runServer(args []string, stderr io.Writer, assembly *registry.Assembly, conditions registry.Conditions) int {
	flags := flag.NewFlagSet("platform server", flag.ContinueOnError)
	flags.SetOutput(stderr)
	httpAddr := flags.String("http-addr", "127.0.0.1:8000", "HTTP listen address")
	grpcAddr := flags.String("grpc-addr", "127.0.0.1:9000", "gRPC listen address")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}

	standalone := os.Getenv("THINGS_POSTGRES_DSN") == "" && os.Getenv("THINGS_POSTGRES_DSN_FILE") == ""
	var index *registry.Registry
	if standalone {
		index = assembly.Compiled(registry.Conditions{})
	} else {
		var err error
		index, err = readRegistry(context.Background(), assembly, conditions, "api")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	httpServer, grpcServer := servers(*httpAddr, *grpcAddr, index, standalone)
	app := kratos.New(kratos.Name("things"), kratos.Version(buildinfo.Current().Version), kratos.Server(httpServer, grpcServer))
	if err := app.Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func servers(httpAddr, grpcAddr string, index *registry.Registry, standalone bool) (*http.Server, *grpc.Server) {
	check := func(op string) error {
		if standalone && op != platformv1.OperationVersionServiceGetVersion {
			return kerrors.NotFound("STANDALONE", "only build identity is available without PostgreSQL")
		}
		return index.CheckRoute(op)
	}
	guard := func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, in any) (any, error) {
			tr, ok := transport.FromServerContext(ctx)
			if !ok {
				return nil, kerrors.Forbidden("MISSING_OPERATION", "missing server transport")
			}
			if err := check(tr.Operation()); err != nil {
				return nil, err
			}
			return next(ctx, in)
		}
	}
	httpServer := http.NewServer(http.Address(httpAddr), http.ResponseEncoder(encodeResponse), http.Middleware(guard))
	// Kratos registers its own health, reflection and admin services before the
	// module assembly. Preserve these transport services in degraded mode.
	var builtins map[string]ggrpc.ServiceInfo
	checkRPC := func(op string) error {
		service, _, _ := strings.Cut(strings.TrimPrefix(op, "/"), "/")
		if _, ok := builtins[service]; ok {
			return nil
		}
		return check(op)
	}
	grpcServer := grpc.NewServer(grpc.Address(grpcAddr), grpc.UnaryInterceptor(func(ctx context.Context, req any, info *ggrpc.UnaryServerInfo, next ggrpc.UnaryHandler) (any, error) {
		if err := checkRPC(info.FullMethod); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}), grpc.StreamInterceptor(func(srv any, ss ggrpc.ServerStream, info *ggrpc.StreamServerInfo, next ggrpc.StreamHandler) error {
		if err := checkRPC(info.FullMethod); err != nil {
			return err
		}
		return next(srv, ss)
	}))
	builtins = grpcServer.GetServiceInfo()
	onlyService := ""
	if standalone {
		onlyService = platformv1.VersionService_ServiceDesc.ServiceName
	}
	index.Mount(httpServer, grpcServer, onlyService)
	return httpServer, grpcServer
}

// The generated HTTP clients and OpenAPI use protobuf JSON names for application/json.
func encodeResponse(w stdhttp.ResponseWriter, r *stdhttp.Request, value any) error {
	message, ok := value.(proto.Message)
	codec, _ := http.CodecForRequest(r, "Accept")
	if !ok || codec.Name() != "json" {
		return http.DefaultResponseEncoder(w, r, value)
	}
	data, err := protojson.Marshal(message)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(data)
	return err
}
