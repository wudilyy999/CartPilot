package main

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"golang.org/x/sync/errgroup"
)

const mqView = "ops:mq:view"
const mqHandle = "ops:deadletter:handle"

func (a *app) messageRoutes(route func(string, string, mode, action)) {
	for _, v := range []struct{ path, op string }{{"/ops/mq/topics", "topics"}, {"/ops/outbox", "outbox"}, {"/ops/jobs", "jobs"}, {"/ops/mq/dead-letters", "letters"}} {
		route("GET "+v.path, mqView, read, a.queueRows(v.op))
	}
	route("GET /ops/mq/dead-letters/{id}", mqView, read, a.queueLetter("detail"))
	for _, op := range []string{"discard", "replay"} {
		route("POST /ops/mq/dead-letters/{id}/"+op, mqHandle, replayableRPCWrite, a.queueLetter(op))
	}
}

func (a *app) opsCall(ctx context.Context, r *request, service, op string, in, out any) error {
	addr, ok := a.opsServices[service]
	if !ok {
		return errs.Degraded(service)
	}
	return opsapi.Call(ctx, a.signer, r.staff.id, service, addr, op, in, out)
}

func (a *app) queueRows(op string) action {
	return func(r *request) (any, error) {
		if len(a.opsServices) == 0 {
			return nil, errs.Degraded("ops_services")
		}
		var p page
		q := opsapi.QueueRequest{}
		if op == "letters" {
			var err error
			p, err = paging(r)
			if err != nil {
				return nil, err
			}
			q.Status = r.URL.Query().Get("status")
			if q.Status == "" {
				q.Status = "open"
			}
			if !slices.Contains([]string{"open", "discarded", "replayed", "all"}, q.Status) {
				return nil, errs.InvalidField("status", "未知处理状态")
			}
			q.Topic = r.URL.Query().Get("topic")
		}
		services := make([]string, 0, len(a.opsServices))
		for name := range a.opsServices {
			services = append(services, name)
		}
		sort.Strings(services)
		lists := make([]opsapi.Rows, len(services))
		unavailable := make([]bool, len(services))
		// 总数和明细在每个服务共用一次快照，服务间按名称稳定分页。
		if op != "letters" {
			var g errgroup.Group
			for i, name := range services {
				g.Go(func() error {
					if err := a.opsCall(r.Context(), r, name, op, q, &lists[i]); err != nil {
						a.log.WarnContext(r.Context(), "读取运营数据失败", "service", name, "operation", op, "err", err)
						unavailable[i] = true
					}
					return nil
				})
			}
			_ = g.Wait()
		}
		missing := []string{}
		items := []object{}
		var total int64
		skip := p.offset()
		for i, name := range services {
			list := lists[i]
			if op == "letters" {
				q.Offset, q.Limit = skip, p.size-len(items)
				if err := a.opsCall(r.Context(), r, name, op, q, &list); err != nil {
					a.log.WarnContext(r.Context(), "读取死信页失败", "service", name, "err", err)
					unavailable[i] = true
				} else {
					total += list.Total
					skip = max(0, skip-int(list.Total))
				}
			}
			if unavailable[i] {
				missing = append(missing, name)
				continue
			}
			for _, row := range list.Items {
				row["service"] = name
				if op == "letters" {
					row["id"] = name + "." + row["id"].(string)
				}
				items = append(items, row)
			}
		}
		if len(missing) == len(services) {
			return nil, errs.Degraded("ops_services")
		}
		result := object{"items": items}
		if op == "letters" {
			result = p.result(items, total)
		}
		result["unavailable_services"] = missing
		return result, nil
	}
}

func (a *app) queueLetter(op string) action {
	return func(r *request) (any, error) {
		name, raw, ok := strings.Cut(r.PathValue("id"), ".")
		if !ok || a.opsServices[name] == "" {
			return nil, errs.NotFound
		}
		id, err := parseID(raw, "id")
		if err != nil {
			return nil, err
		}
		q := opsapi.QueueRequest{ID: id, Review: r.staff.allows(reviewReplay)}
		if op != "detail" {
			var input struct {
				Reason string `json:"reason"`
			}
			if err := decode(r, &input); err != nil {
				return nil, err
			}
			r.reason = strings.TrimSpace(input.Reason)
			if !textSize(r.reason, 0, 500) || (op == "discard" && r.reason == "") {
				return nil, errs.InvalidField("reason", "弃置必须填写原因，说明最多 500 字")
			}
			q.RequestID, q.Reason = r.id, r.reason
			r.refs = []string{r.PathValue("id")}
			if err := r.persistIntent(); err != nil {
				return nil, err
			}
		}
		if op == "replay" {
			var reply opsapi.QueueResolution
			if err := a.opsCall(r.Context(), r, name, op, q, &reply); err != nil {
				return nil, err
			}
			if ref := reply.Review; ref != nil {
				if name != "order" || !q.Review {
					return nil, errs.PermissionDenied
				}
				if _, err := a.submitReviewReplay(r, ref.EventID, ref.MessageID); err != nil {
					return nil, err
				}
				reply.Status = "replayed"
			}
			return object{"id": r.PathValue("id"), "status": reply.Status}, nil
		}
		var out object
		if err := a.opsCall(r.Context(), r, name, op, q, &out); err != nil {
			return nil, err
		}
		out["id"] = r.PathValue("id")
		return out, nil
	}
}
