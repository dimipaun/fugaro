package credsvc

import (
	"context"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/creds"
)

// ComputerStore reads and writes the signed-in computers, at the contract's own
// root and never among the phones' devices.
type ComputerStore struct{ DB creds.DB }

func computerPath(uid string) string { return computersession.ComputersRoot + "/" + uid }

// Computer reads one computer's node, reporting false when there is none.
func (s ComputerStore) Computer(ctx context.Context, uid string) (computersession.Computer, bool, error) {
	var node computersession.Computer
	if err := checkMobileUID(uid); err != nil {
		return node, false, err
	}
	_, found, err := s.DB.GetETag(ctx, computerPath(uid), &node)
	if err != nil {
		return computersession.Computer{}, false, &mobileStoreFault{Path: computerPath(uid), Err: err}
	}
	return node, found, nil
}

func (s ComputerStore) write(ctx context.Context, uid string, node computersession.Computer) error {
	return s.patch(ctx, uid, node)
}

func (s ComputerStore) remove(ctx context.Context, uid string) error {
	return s.patch(ctx, uid, nil)
}

func (s ComputerStore) patch(ctx context.Context, uid string, node any) error {
	if err := checkMobileUID(uid); err != nil {
		return err
	}
	if err := s.DB.Patch(ctx, computersession.ComputersRoot, map[string]any{uid: node}); err != nil {
		return &mobileStoreFault{Path: computerPath(uid), Err: err}
	}
	return nil
}

// setRole is errMobileDeviceGone for a node a removal has deleted meanwhile.
func (s ComputerStore) setRole(ctx context.Context, uid string, role access.Role) error {
	if err := checkMobileUID(uid); err != nil {
		return err
	}
	return setNodeRole(ctx, s.DB, computerPath(uid), role)
}
