package main

import (
	"context"
	"fmt"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/doctor"
)

// serviceDoctorCheck is the doctor's service line for this user's service.
func serviceDoctorCheck(ctx context.Context) *doctor.Check {
	svc, err := userService()
	if err != nil {
		return nil
	}
	return serviceDoctorCheckFor(ctx, svc)
}

// serviceDoctorCheckFor reports a service file whose program is gone or is
// not the binary running now. With no service file there is no line.
func serviceDoctorCheckFor(_ context.Context, svc daemon.Service) *doctor.Check {
	f, err := svc.BinaryFinding()
	if err != nil {
		return &doctor.Check{Name: "service", Status: doctor.StatusWarn,
			Detail: "cannot read the service file " + svc.Path(), Fix: "togo service install"}
	}
	fix := "run togo service install from the binary you want to keep"
	switch f.Kind {
	case daemon.BinaryMissing:
		return &doctor.Check{Name: "service", Status: doctor.StatusWarn,
			Detail: fmt.Sprintf("%s runs %s, which is not there; the helper runs outside the service, so it does not start at login or restart after a crash", svc.Path(), f.Program),
			Fix:    fix}
	case daemon.BinaryOther:
		return &doctor.Check{Name: "service", Status: doctor.StatusNote,
			Detail: fmt.Sprintf("%s runs %s, not %s", svc.Path(), f.Program, svc.Exe),
			Fix:    fix}
	case daemon.BinaryOK:
		return &doctor.Check{Name: "service", Status: doctor.StatusOK, Detail: "runs " + f.Program}
	}
	return nil
}
