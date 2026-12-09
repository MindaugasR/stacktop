package systemd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/godbus/dbus/v5"
)

// unit is one entry of Manager.ListUnits.
type unit struct {
	Name, Description, Load, Active, Sub, Followed string
	Path                                           dbus.ObjectPath
}

// manager is the small slice of systemd's D-Bus API the module uses. It is an
// interface so tests can use a fake instead of a running systemd.
type manager interface {
	ListUnits(ctx context.Context) ([]unit, error)
	// UnitProps returns the properties of the Unit interface and, for services,
	// of the Service interface, merged into one map.
	UnitProps(ctx context.Context, u unit) (map[string]any, error)
	Close()
}

const (
	dest     = "org.freedesktop.systemd1"
	mgrPath  = "/org/freedesktop/systemd1"
	mgrIface = "org.freedesktop.systemd1.Manager"
)

type dbusManager struct{ conn *dbus.Conn }

// dialSystem connects to the system bus. No root needed: reading unit state is
// allowed for every user by default.
func dialSystem() (manager, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return &dbusManager{conn: conn}, nil
}

func (d *dbusManager) Close() { _ = d.conn.Close() }

func (d *dbusManager) ListUnits(ctx context.Context) ([]unit, error) {
	var raw []struct {
		Name, Description, Load, Active, Sub, Followed string
		Path                                           dbus.ObjectPath
		JobID                                          uint32
		JobType                                        string
		JobPath                                        dbus.ObjectPath
	}
	if err := d.conn.Object(dest, mgrPath).CallWithContext(ctx, mgrIface+".ListUnits", 0).Store(&raw); err != nil {
		return nil, err
	}
	out := make([]unit, len(raw))
	for i, r := range raw {
		out[i] = unit{r.Name, r.Description, r.Load, r.Active, r.Sub, r.Followed, r.Path}
	}
	return out, nil
}

func (d *dbusManager) UnitProps(ctx context.Context, u unit) (map[string]any, error) {
	out := map[string]any{}
	obj := d.conn.Object(dest, u.Path)
	ifaces := []string{"org.freedesktop.systemd1.Unit"}
	if strings.HasSuffix(u.Name, ".service") {
		ifaces = append(ifaces, "org.freedesktop.systemd1.Service")
	}
	var firstErr error
	for _, iface := range ifaces {
		var props map[string]dbus.Variant
		if err := obj.CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, iface).Store(&props); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for k, v := range props {
			out[k] = v.Value()
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// describe turns a D-Bus error into a message with a hint (SPEC §11).
func describe(err error) string {
	var de dbus.Error
	switch {
	case errors.As(err, &de) && de.Name == "org.freedesktop.DBus.Error.AccessDenied":
		return "systemd: access denied by D-Bus policy (polkit); reading unit state is normally allowed for every user"
	case strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "connect"):
		return "systemd: cannot reach the system D-Bus (/run/dbus/system_bus_socket): " + err.Error()
	}
	return fmt.Sprintf("systemd: %v", err)
}
