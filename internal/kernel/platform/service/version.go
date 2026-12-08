package service

import (
	"context"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
)

type VersionService struct {
	platformv1.UnimplementedVersionServiceServer
}

func (*VersionService) GetVersion(context.Context, *platformv1.GetVersionRequest) (*platformv1.GetVersionResponse, error) {
	info := buildinfo.Current()
	return &platformv1.GetVersionResponse{
		Version: info.Version,
		Commit:  info.Commit,
	}, nil
}
