package main

import (
	"flag"
	"fmt"
	"io"
	stdhttp "net/http"

	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/transport/grpc"
	"github.com/go-kratos/kratos/v3/transport/http"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
	"github.com/WenshuaiDev/things/internal/kernel/platform/service"
)

func runServer(args []string, stderr io.Writer) int {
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

	versionService := &service.VersionService{}
	httpServer := http.NewServer(http.Address(*httpAddr), http.ResponseEncoder(encodeResponse))
	grpcServer := grpc.NewServer(grpc.Address(*grpcAddr))
	platformv1.RegisterVersionServiceHTTPServer(httpServer, versionService)
	platformv1.RegisterVersionServiceServer(grpcServer, versionService)
	app := kratos.New(kratos.Name("things"), kratos.Version(buildinfo.Current().Version), kratos.Server(httpServer, grpcServer))
	if err := app.Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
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
