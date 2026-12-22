package memberfiles

import (
	"context"
	"io"

	clusterMemberfiles "github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/system"
)

// Source lists and reads the file sets stored on the other cluster members.
type Source interface {
	RemoteUnits(ctx context.Context, stores []string) ([]clusterMemberfiles.RemoteUnit, error)
	OpenRemoteUnit(ctx context.Context, unit clusterMemberfiles.RemoteUnit) (io.ReadCloser, error)
}

type memberFiles struct {
	source Source
}

var _ system.MemberFilesRepo = memberFiles{}

func New(source Source) memberFiles {
	return memberFiles{
		source: source,
	}
}

func (m memberFiles) GetRemote(ctx context.Context, stores []string) ([]system.MemberFiles, error) {
	units, err := m.source.RemoteUnits(ctx, stores)
	if err != nil {
		return nil, err
	}

	sets := make([]system.MemberFiles, 0, len(units))
	for _, unit := range units {
		sets = append(sets, system.MemberFiles{
			Store:         unit.Store,
			Name:          unit.Name,
			MemberName:    unit.MemberName,
			MemberAddress: unit.MemberAddress,
		})
	}

	return sets, nil
}

func (m memberFiles) Open(ctx context.Context, files system.MemberFiles) (io.ReadCloser, error) {
	return m.source.OpenRemoteUnit(ctx, clusterMemberfiles.RemoteUnit{
		FileUnit:      domain.FileUnit{Store: files.Store, Name: files.Name},
		MemberName:    files.MemberName,
		MemberAddress: files.MemberAddress,
	})
}
