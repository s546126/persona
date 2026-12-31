package extmgr

// Bringing a rented computer back (docs/design/machine-cloud-ops.md "Start and reconnect", "Keep online"): the
// manager's side of internal/extmgr/cloudkeep, which follows starts up and keeps computers online, and the routes that
// switch the second on and off. Every start and restart it makes goes through cloudAct like anyone else's.

import (
	"context"
	"net/http"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/extmgr/cloudkeep"
	"github.com/nwverse/persona/server/internal/i18n"
)

// cloudReconnector is the devices' Reconnect (devices.Devices.Reconnect): connect a computer's node again.
type cloudReconnector interface {
	Reconnect(id string) error
}

var _ cloudReconnector = (*devices.Devices)(nil)

// cloudKeepHost is the manager as cloudkeep needs it.
type cloudKeepHost struct{ h *Manager }

// cloudBack is the manager's recoveries and keeper, made on first use.
func (h *Manager) cloudBack() (*cloudkeep.Recoveries, *cloudkeep.Keeper) {
	h.cloud.once.Do(func() {
		h.cloud.recoveries = cloudkeep.NewRecoveries(cloudKeepHost{h})
		h.cloud.keeper = cloudkeep.NewKeeper(cloudKeepHost{h}, h.cloud.recoveries)
	})
	return h.cloud.recoveries, h.cloud.keeper
}

func (c cloudKeepHost) Bindings(ctx context.Context) ([]wire.CloudBinding, error) {
	return c.h.cloudBindings(ctx)
}
func (c cloudKeepHost) Canonical(extension string) string   { return c.h.cloudCanonical(extension) }
func (c cloudKeepHost) Name(mid wire.CloudMachineID) string { return c.h.machineName(string(mid)) }
func (c cloudKeepHost) Lang() i18n.Lang                     { return c.h.userLang() }
func (c cloudKeepHost) Logf(format string, args ...any)     { c.h.logf(format, args...) }
func (c cloudKeepHost) Idle() bool                          { return c.h.drQuarantined() || len(c.h.machinesNow()) == 0 }

func (c cloudKeepHost) Look(ctx context.Context, lang i18n.Lang, b wire.CloudBinding) cloudkeep.Seen {
	t, f := c.h.cloudTargetOf(b.Extension, b.Provider)
	if f != nil {
		if f.code == codeCloudNotInstalled {
			return cloudkeep.Uninstalled()
		}
		return cloudkeep.Seen{}
	}
	inst, f := c.h.cloudInstance(ctx, lang, t, wire.CloudInstanceRef{Account: b.Account, ID: b.Instance}, true)
	switch {
	case f != nil && f.code == codeCloudNotFound:
		return cloudkeep.Missing()
	case f != nil:
		return cloudkeep.Seen{}
	}
	c.h.cloudNoteSeen(ctx, []cloudSeenNote{{machineID: b.MachineID, p: t.p, inst: inst}})
	return cloudkeep.Answered(inst)
}

func (c cloudKeepHost) Act(ctx context.Context, b wire.CloudBinding, action wire.CloudActionKind) error {
	m := c.h.localMachine(string(b.MachineID))
	if m == nil {
		return cloudErr("no_machine")
	}
	in := wire.CloudActionRequest{Action: action, Confirm: true, Reconnect: action == wire.CloudActionKindStart}
	_, f := c.h.cloudAct(ctx, c.h.userLang(), cloudkeep.Actor, m, in, &b)
	switch {
	case f == nil:
		return nil
	case f.code == codeCloudRefused:
		return cloudkeep.ErrRefused
	case f.code == codeCloudDeadline, f.code == codeCloudPluginFailed:
		return cloudkeep.ErrLost
	}
	return f.err
}

// Online reports whether the devices list mid as online now.
func (c cloudKeepHost) Online(mid wire.CloudMachineID) bool {
	m := c.h.machineByID(string(mid))
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.online
}

func (c cloudKeepHost) Reconnect(mid wire.CloudMachineID) bool {
	rc, ok := c.h.opts.Devices.(cloudReconnector)
	if ok {
		if err := rc.Reconnect(string(mid)); err != nil {
			c.h.logf("cloud: reconnecting %s: %v", mid, err)
		}
	}
	return ok
}

func (c cloudKeepHost) Tell(ctx context.Context, n assistantwire.Notification) {
	if c.h.opts.Hub == nil {
		return
	}
	if _, err := buswire.Call(ctx, c.h.opts.Hub, assistantwire.NotifyMethod, assistantwire.NotifyRequest{Notification: n}); err != nil {
		c.h.logf("cloud: telling the owner: %v", err)
	}
}

// cloudKeepLoop keeps the computers online that their owner asked for.
func (h *Manager) cloudKeepLoop(ctx context.Context) {
	if h.store != nil {
		_, keeper := h.cloudBack()
		keeper.Run(ctx, h.store, h.started)
	}
}

// cloudKeeps are how keeping the computers of bindings online goes, those ever switched on.
func (h *Manager) cloudKeeps(ctx context.Context, bindings []wire.CloudBinding, lang i18n.Lang) ([]wire.CloudKeep, error) {
	if h.store == nil {
		return []wire.CloudKeep{}, nil
	}
	_, keeper := h.cloudBack()
	return keeper.List(ctx, h.store, bindings, lang)
}

// getCloudKeeps: GET /api/v1/extensions/-/cloud/keep → wire.CloudKeeps. No program is asked.
func (h *Manager) getCloudKeeps(w http.ResponseWriter, r *http.Request) {
	bindings, err := h.cloudBindings(r.Context())
	var out wire.CloudKeeps
	if err == nil {
		out.Keeps, err = h.cloudKeeps(r.Context(), bindings, h.offloadLang(r))
	}
	if err != nil {
		h.writeCloudErr(w, r, cloudStoreFailure(err))
		return
	}
	writeJSON(w, out)
}

// putCloudKeep: PUT /api/v1/machines/{mid}/cloud/keep wire.CloudKeepRequest → wire.CloudKeep. On is a person's yes to
// starts and restarts within the limits, so it takes confirm, and a provider that can be asked now.
func (h *Manager) putCloudKeep(w http.ResponseWriter, r *http.Request, m *Machine) {
	var in wire.CloudKeepRequest
	if !cloudBody(w, r, "CloudKeepRequest", &in) {
		h.writeCloudErr(w, r, cloudFail(http.StatusBadRequest, codeCloudBadRequest, cloudErr("bad_request")))
		return
	}
	b, _, f := h.cloudBound(r.Context(), m)
	if f == nil && in.On && !in.Confirm {
		f = cloudFail(http.StatusBadRequest, codeCloudConfirmFirst, cloudErr("confirmation_required"))
		f.safety = wire.CloudSafetyConfirm
	}
	if f != nil && (in.On || b.Instance == "") {
		h.writeCloudErr(w, r, f)
		return
	}
	var out wire.CloudKeep
	bindings, err := h.cloudBindings(r.Context())
	if err == nil {
		_, keeper := h.cloudBack()
		out, err = keeper.Set(r.Context(), h.store, bindings, b, in, h.offloadLang(r))
	}
	if err != nil {
		h.writeCloudErr(w, r, cloudStoreFailure(err))
		return
	}
	action := map[bool]string{true: "keep_on", false: "keep_off"}[in.On]
	h.cloudAudit(r.Context(), auditCloudKeep, actorOf(r.Context()), b.Extension, b.MachineID, b.Provider, b.Instance, action, wire.CloudSafetyConfirm, cloudOutcomeDone)
	writeJSON(w, out)
}
