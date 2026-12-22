package cli

//fugaro:labels setup

import (
	"context"
	"errors"
	"testing"

	roleaccess "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// creatingEngine is the tail step's engine at a creating setup: the Firebase
// stage has made the database, which holds no roster yet, and the run's own
// admin list names the caller.
func creatingEngine(t *testing.T, resumed bool) (*initEngine, string) {
	t.Helper()
	e, _, _, db := adminListStepEngine(t, func(lc *localcfg.Config) {
		lc.Terraform.Admins = []string{"user:owner@example.com"}
	})
	db.Set(roleaccess.PathNode, nil)
	e.r.o.door = setupDoor.name
	if resumed {
		e.r.resumedCreation = "created"
	} else {
		e.r.res.Created = initProject
	}
	return e, e.lc.BucketURL()
}

func TestCreatingSetupSeedsTheRosterAndWritesTheAdminList(t *testing.T) {
	e, url := creatingEngine(t, false)
	e.writeAdminList(context.Background())
	node, err := roleaccess.Read(context.Background(), e.accessDB)
	if err != nil || !node.Found {
		t.Fatalf("no roster node after a creating setup (%v)", err)
	}
	assertAdminList(t, url, []string{"owner@example.com"}, "after a creating setup,")
}

func TestCreatingSetupAdminListNamesTheCaller(t *testing.T) {
	e, url := creatingEngine(t, false)
	e.lc.Terraform.Admins = []string{"user:me@example.com"}
	e.writeAdminList(context.Background())
	assertAdminList(t, url, []string{"me@example.com"}, "after a creating setup,")
}

func TestCreatingSetupWritesTheListWithAnOwnerStepLeft(t *testing.T) {
	e, url := creatingEngine(t, false)
	e.r.res.LeftForYou = []initflow.Left{{}}
	e.writeAdminList(context.Background())
	assertAdminList(t, url, []string{"owner@example.com"}, "with an owner step left,")
}

func TestResumedSetupWritesTheAdminList(t *testing.T) {
	e, url := creatingEngine(t, true)
	e.writeAdminList(context.Background())
	assertAdminList(t, url, []string{"owner@example.com"}, "after a resumed creation,")
}

func TestCreateProjectOverAnExistingInstallationWritesNoList(t *testing.T) {
	e, url := creatingEngine(t, true)
	e.old = []byte("name: x\n")
	e.writeAdminList(context.Background())
	b := adminListBucket(t, url)
	if _, _, err := b.ReadMaxStrict(context.Background(), roleaccess.PathAdminList, roleaccess.MaxAdminListBytes); !errors.Is(err, blobx.ErrNotExist) {
		t.Errorf("a setup over an existing installation wrote %s (%v)", roleaccess.PathAdminList, err)
	}
}

func TestANewMachineOverAnExistingInstallationWritesNoList(t *testing.T) {
	e, url := creatingEngine(t, true)
	e.newMachine = "wrote this machine's local config from the existing installation, applied nothing"
	e.writeAdminList(context.Background())
	b := adminListBucket(t, url)
	if _, _, err := b.ReadMaxStrict(context.Background(), roleaccess.PathAdminList, roleaccess.MaxAdminListBytes); !errors.Is(err, blobx.ErrNotExist) {
		t.Errorf("a new machine wrote %s (%v)", roleaccess.PathAdminList, err)
	}
}

func TestACreatingSetupDoesNotReseedOverTheMigrationMarker(t *testing.T) {
	e, _, _, db := adminListStepEngine(t, func(lc *localcfg.Config) {
		lc.Terraform.Admins = []string{"user:owner@example.com"}
	})
	db.Set(roleaccess.PathNode, nil)
	db.Set(roleaccess.PathMigrated, true)
	e.r.o.door = setupDoor.name
	e.r.res.Created = initProject
	e.writeAdminList(context.Background())
	if v := db.Value(roleaccess.PathNode); v != nil {
		t.Errorf("the roster was re-seeded over the migration marker: %v", v)
	}
}
