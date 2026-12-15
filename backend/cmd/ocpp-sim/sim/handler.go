package sim

import (
	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/lorenzodonini/ocpp-go/ocppj"
)

// cpHandler answers the CSMS's Core profile requests. It runs on the library's
// read goroutine, so it only asks the engine (which never blocks on the
// network) and returns; the answer is what the CSMS's command waits for.
//
// Profiles other than Core have no handler: the library answers those requests
// (TriggerMessage, SetChargingProfile, UpdateFirmware, ...) with a CALLERROR
// NotSupported, and so it does for actions it does not know. Nothing crashes.
type cpHandler struct {
	s *Sim
	c *conn
}

var _ core.ChargePointHandler = (*cpHandler)(nil)

func errStopped() error {
	return ocpp.NewError(ocppj.GenericError, "the simulator is shutting down", "")
}

func (h *cpHandler) OnRemoteStartTransaction(req *core.RemoteStartTransactionRequest) (*core.RemoteStartTransactionConfirmation, error) {
	h.c.owe()
	st, ok := callEngine(h.s.eng, func() types.RemoteStartStopStatus { return h.s.eng.remoteStart(req.ConnectorId, req.IdTag) })
	if !ok {
		return nil, errStopped()
	}
	return core.NewRemoteStartTransactionConfirmation(st), nil
}

func (h *cpHandler) OnRemoteStopTransaction(req *core.RemoteStopTransactionRequest) (*core.RemoteStopTransactionConfirmation, error) {
	h.c.owe()
	st, ok := callEngine(h.s.eng, func() types.RemoteStartStopStatus { return h.s.eng.remoteStop(req.TransactionId) })
	if !ok {
		return nil, errStopped()
	}
	return core.NewRemoteStopTransactionConfirmation(st), nil
}

func (h *cpHandler) OnChangeAvailability(req *core.ChangeAvailabilityRequest) (*core.ChangeAvailabilityConfirmation, error) {
	h.c.owe()
	st, ok := callEngine(h.s.eng, func() core.AvailabilityStatus {
		return h.s.eng.changeAvailability(req.ConnectorId, req.Type)
	})
	if !ok {
		return nil, errStopped()
	}
	return core.NewChangeAvailabilityConfirmation(st), nil
}

func (h *cpHandler) OnReset(req *core.ResetRequest) (*core.ResetConfirmation, error) {
	h.c.owe()
	st, ok := callEngine(h.s.eng, func() core.ResetStatus { return h.s.eng.reset(req.Type == core.ResetTypeHard) })
	if !ok {
		return nil, errStopped()
	}
	return core.NewResetConfirmation(st), nil
}

// The rest of Core is answered "no" in the way OCPP provides for each.

func (h *cpHandler) OnChangeConfiguration(*core.ChangeConfigurationRequest) (*core.ChangeConfigurationConfirmation, error) {
	h.c.owe()
	h.s.eng.logIn(core.ChangeConfigurationFeatureName, 0, string(core.ConfigurationStatusNotSupported), "")
	return core.NewChangeConfigurationConfirmation(core.ConfigurationStatusNotSupported), nil
}

func (h *cpHandler) OnClearCache(*core.ClearCacheRequest) (*core.ClearCacheConfirmation, error) {
	h.c.owe()
	h.s.eng.logIn(core.ClearCacheFeatureName, 0, string(core.ClearCacheStatusRejected), "")
	return core.NewClearCacheConfirmation(core.ClearCacheStatusRejected), nil
}

func (h *cpHandler) OnDataTransfer(*core.DataTransferRequest) (*core.DataTransferConfirmation, error) {
	h.c.owe()
	h.s.eng.logIn(core.DataTransferFeatureName, 0, string(core.DataTransferStatusUnknownVendorId), "")
	return core.NewDataTransferConfirmation(core.DataTransferStatusUnknownVendorId), nil
}

func (h *cpHandler) OnGetConfiguration(*core.GetConfigurationRequest) (*core.GetConfigurationConfirmation, error) {
	h.c.owe()
	h.s.eng.logIn(core.GetConfigurationFeatureName, 0, "Empty", "")
	return core.NewGetConfigurationConfirmation(nil), nil
}

func (h *cpHandler) OnUnlockConnector(*core.UnlockConnectorRequest) (*core.UnlockConnectorConfirmation, error) {
	h.c.owe()
	h.s.eng.logIn(core.UnlockConnectorFeatureName, 0, string(core.UnlockStatusNotSupported), "")
	return core.NewUnlockConnectorConfirmation(core.UnlockStatusNotSupported), nil
}
