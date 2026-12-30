package capturing

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"harness/internal/capture"
	"harness/internal/skills"
	"harness/internal/tools"
)

func (c *Captures) validateChangeAPI(d Deps, mutation *routeMutation) error {
	action := mutation.Change.Action
	old, next := mutation.Before.Draft, mutation.After.Draft
	if mutation.Old != nil && mutation.Old.API != nil {
		if action == "correct" && old.Destination.Change == nil {
			return errors.New("this destination can’t be changed from here")
		}
		if action != "correct" && old.Destination.TakeBack == nil {
			return errors.New("this destination can’t be taken back from here")
		}
		if mutation.Old.API.Reply == nil || mutation.Old.API.Reply.ID == "" {
			return errors.New("the destination did not return a record id")
		}
		if _, err := mutationServiceInfo(d.RouteService, old, mutation.Old.API.ServiceIdentity); err != nil {
			return err
		}
	}
	if action == "take_back" || next.Destination.Kind != "api" {
		return nil
	}
	if action == "correct" {
		if mutation.Old == nil || mutation.Old.API == nil {
			return errors.New("the saved API receipt is missing")
		}
		copy := *mutation.Old
		apiCopy := *copy.API
		copy.API = &apiCopy
		mutation.New = &copy
		return nil
	}
	if action == "move" && next.Destination.TakeBack == nil {
		return errors.New("the new destination can’t take back a delivery if the move fails")
	}
	var prior string
	if mutation.New != nil && mutation.New.API != nil {
		prior = mutation.New.API.ServiceIdentity
	}
	info, err := mutationServiceInfo(d.RouteService, next, prior)
	if err != nil {
		return err
	}
	mutation.New = &routeDelivery{Label: next.Destination.Name, API: &apiDelivery{ServiceIdentity: info.Identity}}
	return nil
}

func mutationServiceInfo(service RouteService, draft *routeDraft, identity string) (tools.CaptureServiceInfo, error) {
	if service == nil {
		return tools.CaptureServiceInfo{}, errors.New("the configured capture service is unavailable")
	}
	info, ok := service.CaptureService(draft.Destination.Service)
	if !ok || identity != "" && info.Identity != identity {
		return tools.CaptureServiceInfo{}, errors.New("the capture service is unavailable or its address changed")
	}
	return info, nil
}

func sendMutationReplacement(ctx context.Context, folder string, record capture.Record, mutation *routeMutation, service RouteService) error {
	if mutation.New == nil || mutation.New.API == nil || mutation.NewSent {
		return nil
	}
	draft := mutation.After.Draft
	spec, destinationID := draft.Destination.Send, ""
	if mutation.Change.Action == "correct" {
		spec, destinationID = draft.Destination.Change, mutation.Old.API.Reply.ID
	}
	result, err := runMutationAPI(ctx, folder, record, mutation.ID+"-send", mutation.New.API.ServiceIdentity, draft, spec, destinationID, service)
	if err != nil {
		return err
	}
	if result.ID == "" {
		result.ID = destinationID
	}
	mutation.New.API.Reply = result
	mutation.NewSent = true
	return rememberMutationReply(folder, mutation)
}

func retireMutationSource(ctx context.Context, folder string, record capture.Record, mutation *routeMutation, service RouteService) error {
	if mutation.Change.Action == "correct" || mutation.Old == nil || mutation.Old.API == nil || mutation.OldDone {
		return nil
	}
	draft := mutation.Before.Draft
	_, err := runMutationAPI(ctx, folder, record, mutation.ID+"-retire", mutation.Old.API.ServiceIdentity, draft,
		draft.Destination.TakeBack, mutation.Old.API.Reply.ID, service)
	if err != nil {
		return err
	}
	mutation.OldDone = true
	return rememberMutationReply(folder, mutation)
}

func takeBackMutationReplacement(ctx context.Context, folder string, record capture.Record, mutation *routeMutation, service RouteService) error {
	if mutation.New == nil || mutation.New.API == nil || !mutation.NewSent {
		return nil
	}
	draft := mutation.After.Draft
	reply := mutation.New.API.Reply
	if reply == nil || reply.ID == "" || draft.Destination.TakeBack == nil {
		return &routeMutationWaiting{"the new destination must confirm its record before it can be taken back"}
	}
	_, err := runMutationAPI(ctx, folder, record, mutation.ID+"-restore", mutation.New.API.ServiceIdentity, draft,
		draft.Destination.TakeBack, reply.ID, service)
	if err != nil {
		return err
	}
	mutation.NewSent = false
	return rememberMutationReply(folder, mutation)
}

func rememberMutationReply(folder string, mutation *routeMutation) error {
	if err := saveRouteMutation(folder, mutation); err != nil {
		return &routeMutationWaiting{"the destination receipt could not be saved yet"}
	}
	return nil
}

func runMutationAPI(ctx context.Context, folder string, record capture.Record, key, identity string, draft *routeDraft,
	spec *skills.CaptureAPIRequest, destinationID string, service RouteService) (*apiReceipt, error) {
	if err := os.Remove(filepath.Join(folder, captureAPISpool)); err != nil && !os.IsNotExist(err) {
		return nil, &routeMutationWaiting{"the previous upload could not be cleaned up"}
	}
	info, err := mutationServiceInfo(service, draft, identity)
	if err != nil {
		return nil, &routeMutationWaiting{err.Error()}
	}
	request, closeBody, err := buildCaptureAPIRequestWithID(folder, record, draft, spec, true, destinationID, record.ID+"-"+key)
	if err != nil {
		return nil, errors.New("the destination request could not be built from the capture")
	}
	defer closeBody()
	request.Identity = info.Identity
	answer := service.SendCapture(ctx, request)
	if answer.Status >= 200 && answer.Status < 300 {
		return &apiReceipt{Status: answer.Status, ID: captureAPIReceiptID(answer.ID)}, nil
	}
	issue, retry := captureAPIIssue(draft.Destination.Service, answer)
	if retry {
		return nil, &routeMutationWaiting{issue.Detail}
	}
	return nil, errors.New(issue.Detail)
}
