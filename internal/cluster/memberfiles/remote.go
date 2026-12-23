package memberfiles

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/FuturFusion/operations-center/internal/domain"
)

// RemoteUnit is a unit stored on another cluster member.
type RemoteUnit struct {
	domain.FileUnit

	MemberName    string
	MemberAddress string
}

// RemoteUnits returns the units of stores stored on the other cluster members.
// It fails if a member storing such units is offline, since its files can not be read.
func (m Mover) RemoteUnits(ctx context.Context, stores []string) ([]RemoteUnit, error) {
	// A misspelled store would leave its files out silently.
	for _, store := range stores {
		err := checkStore(store)
		if err != nil {
			return nil, err
		}
	}

	cluster := m.cluster()
	if cluster == nil {
		return nil, nil
	}

	localID, err := cluster.LocalMemberID()
	if err != nil {
		return nil, err
	}

	members, err := cluster.GetMembersByID(ctx)
	if err != nil {
		return nil, err
	}

	var units []RemoteUnit
	for id, member := range members {
		if id == localID {
			continue
		}

		var memberUnits []RemoteUnit
		for _, repo := range m.repos {
			repoUnits, err := repo.GetUnitsByTarget(ctx, id)
			if err != nil {
				return nil, err
			}

			for _, unit := range repoUnits {
				if slices.Contains(stores, unit.Store) {
					memberUnits = append(memberUnits, RemoteUnit{FileUnit: unit, MemberName: member.Name, MemberAddress: member.Address})
				}
			}
		}

		if len(memberUnits) > 0 && member.IsOffline(cluster.HeartbeatOfflineThreshold()) {
			return nil, domain.NewErrorf(domain.ErrUnavailable, "", "Cluster member %q, which stores %d file sets, is offline", member.Name, len(memberUnits)).
				WithHintf("Bring the cluster member back online, or move its files to another member.")
		}

		units = append(units, memberUnits...)
	}

	return units, nil
}

// OpenRemoteUnit returns the files of unit as a tar archive, read from the member storing it.
func (m Mover) OpenRemoteUnit(ctx context.Context, unit RemoteUnit) (io.ReadCloser, error) {
	cluster := m.cluster()
	if cluster == nil {
		//domain-errors:internal Remote units are only read after the cluster has been set up.
		return nil, errors.New("Cluster is not set up")
	}

	c, err := cluster.MemberClient(unit.MemberAddress)
	if err != nil {
		return nil, err
	}

	rc, _, err := c.GetMemberFile(ctx, unit.Store, unit.Name)
	if err != nil {
		c.CloseIdleConnections()
		return nil, err
	}

	return closeIdleOnClose{ReadCloser: rc, client: c}, nil
}

// closeIdleOnClose closes the connection of a client made for a single request, once its body is closed.
type closeIdleOnClose struct {
	io.ReadCloser

	client interface{ CloseIdleConnections() }
}

func (c closeIdleOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.client.CloseIdleConnections()

	return err
}
