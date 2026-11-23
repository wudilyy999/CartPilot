package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// 只发放当前实现的权限。账号与角色的写权限属于引导管理员，不能通过角色转授。
var permissions = map[string]string{
	mqView: "查看消息与任务", mqHandle: "处理消息死信",
	"system:staff:view": "查看运营账号和角色", "system:audit:view": "查看审计日志",
	"dashboard:view": "查看运营待办", "dashboard:todo:edit": "管理运营待办",
	"merchant:application:view": "查看入驻申请", "merchant:application:decide": "审核入驻申请",
	"merchant:view": "查看商家", "merchant:freeze": "冻结或解冻商家", "merchant:messages:view": "查看商家未读消息计数",
	"product:view": "查看店铺商品", "product:audit": "审核商品", "product:takedown": "强制下架或恢复商品",
	"marketing:view": "查看营销活动", "marketing:edit": "创建及启用平台券", "flash:manage": "管理秒杀",
	"order:view": "按单号查看脱敏订单", "aftersale:view": "查看介入单", "aftersale:arbitrate": "作出售后裁决",
	"finance:settlement:view": "查看店铺资金账户", "finance:payment:view": "查看支付单",
	"ai:view": "查看模型路由及计量",
}

func allPermissions() []string {
	out := make([]string, 0, len(permissions)+2)
	for key := range permissions {
		out = append(out, key)
	}
	out = append(out, "system:staff:edit", "system:role:edit")
	slices.Sort(out)
	return out
}

func (a *app) listPermissions(_ *request) (any, error) {
	items := []object{}
	for _, key := range allPermissions() {
		if label, ok := permissions[key]; ok {
			items = append(items, object{"key": key, "label": label})
		}
	}
	return object{"items": items}, nil
}

type roleInput struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

func (a *app) saveRole(r *request) (any, error) {
	var in roleInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if !textSize(in.Name, 1, 80) || !textSize(in.Description, 0, 255) || len(in.Permissions) == 0 || len(in.Permissions) > len(permissions) {
		return nil, errs.Invalid("请填写角色名和至少一个可分配权限")
	}
	slices.Sort(in.Permissions)
	for i, key := range in.Permissions {
		if _, ok := permissions[key]; !ok || i > 0 && in.Permissions[i-1] == key {
			return nil, errs.InvalidField("permissions", "存在未知、重复或不可分配的权限")
		}
	}
	b, err := json.Marshal(in.Permissions)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var id int64
	if raw := r.PathValue("id"); raw != "" {
		id, err = parseID(raw, "id")
		if err != nil {
			return nil, err
		}
		var current int64
		err := r.q.QueryRowContext(ctx, `SELECT id FROM admin_role WHERE id=? FOR UPDATE`, id).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		_, err = r.q.ExecContext(ctx, `UPDATE admin_role SET name=?,description=?,permissions=? WHERE id=?`, in.Name, strings.TrimSpace(in.Description), b, id)
		if store.IsDuplicate(err) {
			return nil, errs.Conflict("role_name_exists")
		}
		if err != nil {
			return nil, err
		}
		_, err = r.q.ExecContext(ctx, `UPDATE admin_session s JOIN admin_staff_role sr ON sr.staff_id=s.staff_id SET s.revoked=TRUE WHERE sr.role_id=? AND s.revoked=FALSE`, id)
		if err != nil {
			return nil, err
		}
	} else {
		res, err := r.q.ExecContext(ctx, `INSERT INTO admin_role(name,description,permissions) VALUES(?,?,?)`, in.Name, strings.TrimSpace(in.Description), b)
		if store.IsDuplicate(err) {
			return nil, errs.Conflict("role_name_exists")
		}
		if err != nil {
			return nil, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	return object{"id": sid(id)}, nil
}

func (a *app) listRoles(r *request) (any, error) {
	rows, err := r.q.QueryContext(r.Context(), `SELECT r.id,r.name,r.description,r.permissions,(SELECT COUNT(*) FROM admin_staff_role sr WHERE sr.role_id=r.id) FROM admin_role r ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []object{}
	for rows.Next() {
		var id, count int64
		var name, desc string
		var grants []byte
		if err := rows.Scan(&id, &name, &desc, &grants, &count); err != nil {
			return nil, err
		}
		items = append(items, object{"id": sid(id), "name": name, "description": desc, "permissions": json.RawMessage(grants), "staff_count": count})
	}
	return object{"items": items}, rows.Err()
}

type staffInput struct {
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	RoleIDs  []string `json:"role_ids"`
}

func (a *app) saveStaff(r *request) (any, error) {
	var in staffInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	if !textSize(in.Name, 1, 80) || !textSize(in.Title, 0, 80) {
		return nil, errs.Invalid("账号姓名或职位不合法")
	}
	roles, err := listIDs(in.RoleIDs, "role_ids", 1, 20)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var id int64
	if raw := r.PathValue("id"); raw != "" {
		id, err = parseID(raw, "id")
		if err != nil {
			return nil, err
		}
		var root bool
		var current string
		err := r.q.QueryRowContext(ctx, `SELECT root_marker IS NOT NULL,username FROM admin_staff WHERE id=? FOR UPDATE`, id).Scan(&root, &current)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		if root {
			return nil, errs.PermissionDenied
		}
		if in.Username != "" && in.Username != current {
			return nil, errs.InvalidField("username", "账号名不能改动")
		}
		if _, err := r.q.ExecContext(ctx, `UPDATE admin_staff SET name=?,title=? WHERE id=?`, strings.TrimSpace(in.Name), strings.TrimSpace(in.Title), id); err != nil {
			return nil, err
		}
		if _, err := r.q.ExecContext(ctx, `DELETE FROM admin_staff_role WHERE staff_id=?`, id); err != nil {
			return nil, err
		}
		if _, err := r.q.ExecContext(ctx, `UPDATE admin_session SET revoked=TRUE WHERE staff_id=? AND revoked=FALSE`, id); err != nil {
			return nil, err
		}
	} else {
		if !usernamePattern.MatchString(in.Username) {
			return nil, errs.InvalidField("username", "须为 3–64 位，以字母开头，可包含数字和 ._-")
		}
		res, err := r.q.ExecContext(ctx, `INSERT INTO admin_staff(username,name,title,status) VALUES(?,?,?,'pending')`, in.Username, strings.TrimSpace(in.Name), strings.TrimSpace(in.Title))
		if store.IsDuplicate(err) {
			return nil, errs.Conflict("username_exists")
		}
		if err != nil {
			return nil, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	for _, role := range roles {
		n, err := store.Affected(r.q.ExecContext(ctx, `INSERT INTO admin_staff_role(staff_id,role_id) SELECT ?,id FROM admin_role WHERE id=?`, id, role))
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, errs.InvalidField("role_ids", "所选角色不存在")
		}
	}
	out := object{"id": sid(id)}
	if r.Method == "POST" {
		out["status"], out["username"] = "pending", in.Username
	}
	return out, nil
}

func (a *app) setStaffStatus(enable bool) action {
	return func(r *request) (any, error) {
		id, err := parseID(r.PathValue("id"), "id")
		if err != nil {
			return nil, err
		}
		if !enable {
			var in struct {
				Reason string `json:"reason"`
			}
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			if err := reason(r, in.Reason); err != nil {
				return nil, err
			}
		}
		var root, enrolled bool
		ctx := r.Context()
		err = r.q.QueryRowContext(ctx, `SELECT root_marker IS NOT NULL,password_hash IS NOT NULL FROM admin_staff WHERE id=? FOR UPDATE`, id).Scan(&root, &enrolled)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		if root {
			return nil, errs.PermissionDenied
		}
		status := "disabled"
		if enable {
			status = "pending"
			if enrolled {
				status = "active"
			}
		}
		if _, err := r.q.ExecContext(ctx, `UPDATE admin_staff SET status=? WHERE id=?`, status, id); err != nil {
			return nil, err
		}
		_, err = r.q.ExecContext(ctx, `UPDATE admin_session SET revoked=TRUE WHERE staff_id=? AND revoked=FALSE`, id)
		return object{"id": sid(id), "status": status}, err
	}
}

func (a *app) listStaff(r *request) (any, error) {
	ctx := r.Context()
	rows, err := r.q.QueryContext(ctx, `SELECT u.id,u.name,u.title,u.username,u.status,u.last_login_at,u.root_marker IS NOT NULL,r.id,r.name
FROM admin_staff u LEFT JOIN admin_staff_role sr ON sr.staff_id=u.id LEFT JOIN admin_role r ON r.id=sr.role_id ORDER BY u.id,r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []object{}
	var last int64
	for rows.Next() {
		var id int64
		var name, title, username, status string
		var login sql.NullTime
		var roleID sql.NullInt64
		var role sql.NullString
		var root bool
		if err := rows.Scan(&id, &name, &title, &username, &status, &login, &root, &roleID, &role); err != nil {
			return nil, err
		}
		if last != id {
			item := object{"id": sid(id), "name": name, "username": username, "title": title, "status": status, "roles": []string{}, "role_ids": []string{}, "root": root}
			if root {
				item["roles"] = []string{"系统管理员"}
			}
			if login.Valid {
				item["last_login_at"] = stamp(login.Time)
			}
			items = append(items, item)
			last = id
		}
		if roleID.Valid {
			item := items[len(items)-1]
			item["roles"] = append(item["roles"].([]string), role.String)
			item["role_ids"] = append(item["role_ids"].([]string), sid(roleID.Int64))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	roles, err := r.q.QueryContext(ctx, `SELECT id,name FROM admin_role ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer roles.Close()
	options := []object{}
	for roles.Next() {
		var id int64
		var name string
		if err := roles.Scan(&id, &name); err != nil {
			return nil, err
		}
		options = append(options, object{"id": sid(id), "name": name})
	}
	return object{"items": items, "roles": options}, roles.Err()
}

func (a *app) listAudit(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	where := " WHERE 1=1"
	args := []any{}
	values := r.URL.Query()
	if actor := values.Get("actor"); actor != "" {
		if !textSize(actor, 1, 80) || len(actor) > 320 {
			return nil, errs.InvalidField("actor", "操作人过长")
		}
		where += " AND LOCATE(?,actor)>0"
		args = append(args, actor)
	}
	if action := values.Get("action"); action != "" {
		if !textSize(action, 1, 100) || len(action) > 400 {
			return nil, errs.InvalidField("action", "关键词过长")
		}
		where += " AND (LOCATE(?,permission)>0 OR LOCATE(?,target)>0 OR LOCATE(?,summary)>0)"
		args = append(args, action, action, action)
	}
	for _, bound := range []struct{ field, op string }{{"from", ">="}, {"to", "<="}} {
		if raw := values.Get(bound.field); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return nil, errs.InvalidField(bound.field, "须为 RFC3339 时间")
			}
			where += " AND created_at" + bound.op + "?"
			args = append(args, parsed.UTC())
		}
	}
	ctx := r.Context()
	var total int64
	if err := r.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_audit_log`+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := r.q.QueryContext(ctx, `SELECT id,created_at,actor_id,actor,permission,target,summary,result,code,ip,request_id,reason,target_refs FROM admin_audit_log`+where+` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, append(args, p.size, p.offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []object{}
	for rows.Next() {
		var id, actorID int64
		var t time.Time
		var actor, permission, target, summary, result, code, ip, trace, reason string
		var refs []byte
		if err := rows.Scan(&id, &t, &actorID, &actor, &permission, &target, &summary, &result, &code, &ip, &trace, &reason, &refs); err != nil {
			return nil, err
		}
		item := object{"id": sid(id), "time": stamp(t), "actor": actor, "permission": permission, "target": target, "summary": summary, "result": result, "ip": ip, "request_id": trace}
		if actorID != 0 {
			item["actor_id"] = sid(actorID)
		}
		if code != "" {
			item["code"] = code
		}
		if refs != nil {
			item["target_refs"] = json.RawMessage(refs)
		}
		if reason != "" {
			item["reason"] = reason
		}
		items = append(items, item)
	}
	return p.result(items, total), rows.Err()
}

func (a *app) createTodo(r *request) (any, error) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !textSize(in.Title, 1, 160) || !textSize(in.Description, 0, 500) {
		return nil, errs.Invalid("待办标题或说明不合法")
	}
	res, err := r.q.ExecContext(r.Context(), `INSERT INTO admin_todo(title,description,created_by) VALUES(?,?,?)`, strings.TrimSpace(in.Title), strings.TrimSpace(in.Description), r.staff.id)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	return object{"id": sid(id), "status": "open"}, err
}

func (a *app) completeTodo(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	n, err := store.Affected(r.q.ExecContext(r.Context(), `UPDATE admin_todo SET status='done',completed_by=?,completed_at=UTC_TIMESTAMP(3) WHERE id=? AND status='open'`, r.staff.id, id))
	if err != nil {
		return nil, err
	}
	if n == 0 {
		var status string
		err := r.q.QueryRowContext(r.Context(), `SELECT status FROM admin_todo WHERE id=?`, id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		return nil, errs.Conflict(status)
	}
	return object{"id": sid(id), "status": "done"}, nil
}

func (a *app) listTodos(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "":
		status = "open"
	case "open", "done", "all":
	default:
		return nil, errs.InvalidField("status", "需要 open、done 或 all")
	}
	var total int64
	ctx := r.Context()
	if err := r.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_todo WHERE (?='all' OR status=?)`, status, status).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := r.q.QueryContext(ctx, `SELECT id,title,description,status,created_by,created_at,completed_by,completed_at
FROM admin_todo WHERE (?='all' OR status=?) ORDER BY id DESC LIMIT ? OFFSET ?`, status, status, p.size, p.offset())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []object{}
	for rows.Next() {
		var id, creator int64
		var title, desc, status string
		var created time.Time
		var doneBy sql.NullInt64
		var doneAt sql.NullTime
		if err := rows.Scan(&id, &title, &desc, &status, &creator, &created, &doneBy, &doneAt); err != nil {
			return nil, err
		}
		item := object{"id": sid(id), "title": title, "description": desc, "status": status, "created_by": sid(creator), "created_at": stamp(created)}
		if doneAt.Valid {
			item["completed_at"] = stamp(doneAt.Time)
			item["completed_by"] = sid(doneBy.Int64)
		}
		items = append(items, item)
	}
	return p.result(items, total), rows.Err()
}
