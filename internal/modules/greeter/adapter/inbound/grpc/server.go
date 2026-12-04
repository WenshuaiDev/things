package grpc

import (
	"context"

	v1 "things/api/gen/greeter/v1"
	"things/internal/modules/greeter/application/port/in"
)

type Server struct {
	v1.UnimplementedGreeterServer
	useCase in.GreetUseCase
}

func NewServer(useCase in.GreetUseCase) *Server {
	return &Server{useCase: useCase}
}

func (s *Server) Greet(ctx context.Context, req *v1.GreetRequest) (*v1.GreetReply, error) {
	greeting, err := s.useCase.Greet(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	return &v1.GreetReply{Message: greeting.Message, Count: greeting.Count}, nil
}
