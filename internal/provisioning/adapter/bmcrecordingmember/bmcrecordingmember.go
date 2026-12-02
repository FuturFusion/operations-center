// Package bmcrecordingmember gives access to the BMC recordings on the other cluster members.
package bmcrecordingmember

import (
	"context"
	"sync"

	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/internal/cluster/memberfiles"
	"github.com/FuturFusion/operations-center/internal/provisioning"
)

type bmcRecordingMember struct {
	targets memberfiles.Targets
}

var _ provisioning.BMCRecordingMemberPort = bmcRecordingMember{}

// New returns access to the members storing BMC recordings, found through targets.
func New(targets memberfiles.Targets) bmcRecordingMember {
	return bmcRecordingMember{targets: targets}
}

func (b bmcRecordingMember) LocalMemberID(ctx context.Context) (int64, error) {
	return b.targets.LocalID()
}

// GetAllFromOthers asks the members in parallel, so the timeouts of several
// unreachable members do not add up.
func (b bmcRecordingMember) GetAllFromOthers(ctx context.Context, serverName string) ([]provisioning.BMCRecordingMember, error) {
	members, err := b.targets.Others(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]provisioning.BMCRecordingMember, len(members))

	var wg sync.WaitGroup
	for i, member := range members {
		wg.Go(func() {
			result := provisioning.BMCRecordingMember{MemberID: member.ID, MemberName: member.Name}

			result.Err = b.targets.Do(ctx, member.ID, func(ctx context.Context, c client.OperationsCenterClient) error {
				recordings, err := c.GetMemberBMCRecordings(ctx, serverName)
				if err != nil {
					return err
				}

				result.Recordings = recordings.Recordings

				return nil
			})

			results[i] = result
		})
	}

	wg.Wait()

	return results, nil
}
