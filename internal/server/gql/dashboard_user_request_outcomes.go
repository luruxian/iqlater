// 职责: 按成员统计项目内请求的失败次数与网关重试次数，供用量统计页使用。
// 关联文件:
//   internal/server/gql/dashboard.resolvers.go
//   internal/ent/schema/request.go
//   internal/ent/schema/request_execution.go
// 遵循的 Rules:
//   .agents/rules/ent-graphql.md
// 注意事项:
//   失败与重试来自 requests / request_executions，不来自 usage_logs：失败请求通常没有用量行。
//   重试次数 = 发往上游的尝试数 - 有尝试的请求数；网关在发往上游前就拒绝的请求没有尝试，不计重试。
//   成员归属与用量统计一致：requests.user_id 优先，旧数据回落到 API Key 的创建者。
//   普通成员调用时按 onlyUserID 只统计本人；不能只依赖 privacy，系统级 read_requests 会放开全项目。

package gql

import (
	"context"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
)

type userRequestOutcome struct {
	UserID      int
	FirstName   string
	LastName    string
	Email       string
	FailedCount int
	RetryCount  int
}

type requestTimeRange struct {
	since *time.Time
	until *time.Time
}

// joinRequestMember joins api_keys and users so rows group by the member who sent the request.
// reqCol resolves a column of the requests table in the current selector.
func joinRequestMember(s *sql.Selector, reqCol func(string) string) *sql.SelectTable {
	apiKeyTable := sql.Table(apikey.Table)
	userTable := sql.Table("users")

	s.LeftJoin(apiKeyTable).On(
		reqCol(request.FieldAPIKeyID),
		apiKeyTable.C(apikey.FieldID),
	)
	s.Join(userTable).OnP(sql.ExprP(fmt.Sprintf("%s = COALESCE(%s, %s)",
		userTable.C("id"),
		reqCol(request.FieldUserID),
		apiKeyTable.C(apikey.FieldUserID),
	)))

	return userTable
}

func applyRequestTimeRange(s *sql.Selector, reqCol func(string) string, tr requestTimeRange) {
	if tr.since != nil {
		s.Where(sql.GTE(reqCol(request.FieldCreatedAt), *tr.since))
	}
	if tr.until != nil {
		s.Where(sql.LTE(reqCol(request.FieldCreatedAt), *tr.until))
	}
}

// queryUserRequestOutcomes returns failure and retry counts keyed by user ID.
// A non-zero onlyUserID limits the counts to that member.
func (r *queryResolver) queryUserRequestOutcomes(ctx context.Context, projectID int, tr requestTimeRange, onlyUserID int) (map[int]*userRequestOutcome, error) {
	type failedRow struct {
		UserID      int    `json:"user_id"`
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		Email       string `json:"email"`
		FailedCount int64  `json:"failed_count"`
	}

	var failedRows []failedRow

	err := r.client.Request.Query().
		Where(request.ProjectIDEQ(projectID)).
		Modify(func(s *sql.Selector) {
			applyRequestTimeRange(s, s.C, tr)
			userTable := joinRequestMember(s, s.C)
			if onlyUserID != 0 {
				s.Where(sql.EQ(userTable.C("id"), onlyUserID))
			}

			s.Where(sql.EQ(s.C(request.FieldStatus), request.StatusFailed.String()))
			s.Select(
				sql.As(userTable.C("id"), "user_id"),
				sql.As(userTable.C("first_name"), "first_name"),
				sql.As(userTable.C("last_name"), "last_name"),
				sql.As(userTable.C("email"), "email"),
				sql.As(sql.Count(s.C(request.FieldID)), "failed_count"),
			).GroupBy(
				userTable.C("id"),
				userTable.C("first_name"),
				userTable.C("last_name"),
				userTable.C("email"),
			)
		}).Scan(ctx, &failedRows)
	if err != nil {
		return nil, fmt.Errorf("failed to count failed requests by user: %w", err)
	}

	type retryRow struct {
		UserID         int    `json:"user_id"`
		FirstName      string `json:"first_name"`
		LastName       string `json:"last_name"`
		Email          string `json:"email"`
		ExecutionCount int64  `json:"execution_count"`
		RequestCount   int64  `json:"request_count"`
	}

	var retryRows []retryRow

	err = r.client.RequestExecution.Query().
		Modify(func(s *sql.Selector) {
			requestTable := sql.Table(request.Table).As("outcome_requests")
			s.Join(requestTable).On(
				s.C(requestexecution.FieldRequestID),
				requestTable.C(request.FieldID),
			)
			s.Where(sql.EQ(requestTable.C(request.FieldProjectID), projectID))

			applyRequestTimeRange(s, requestTable.C, tr)
			userTable := joinRequestMember(s, requestTable.C)
			if onlyUserID != 0 {
				s.Where(sql.EQ(userTable.C("id"), onlyUserID))
			}

			s.Select(
				sql.As(userTable.C("id"), "user_id"),
				sql.As(userTable.C("first_name"), "first_name"),
				sql.As(userTable.C("last_name"), "last_name"),
				sql.As(userTable.C("email"), "email"),
				sql.As(sql.Count(s.C(requestexecution.FieldID)), "execution_count"),
				sql.As(sql.Count(sql.Distinct(requestTable.C(request.FieldID))), "request_count"),
			).GroupBy(
				userTable.C("id"),
				userTable.C("first_name"),
				userTable.C("last_name"),
				userTable.C("email"),
			)
		}).Scan(ctx, &retryRows)
	if err != nil {
		return nil, fmt.Errorf("failed to count request retries by user: %w", err)
	}

	outcomes := make(map[int]*userRequestOutcome, len(failedRows)+len(retryRows))
	get := func(userID int, firstName, lastName, email string) *userRequestOutcome {
		o, ok := outcomes[userID]
		if !ok {
			o = &userRequestOutcome{UserID: userID, FirstName: firstName, LastName: lastName, Email: email}
			outcomes[userID] = o
		}
		return o
	}

	for _, row := range failedRows {
		get(row.UserID, row.FirstName, row.LastName, row.Email).FailedCount = int(row.FailedCount)
	}
	for _, row := range retryRows {
		get(row.UserID, row.FirstName, row.LastName, row.Email).RetryCount = int(row.ExecutionCount - row.RequestCount)
	}

	return outcomes, nil
}
