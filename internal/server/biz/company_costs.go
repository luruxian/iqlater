// 职责: 汇总公司本月费用，按部门合计、已归档和已删除部门、Token 诊断、测试渠道与其他归类。
// 关联文件:
//   internal/server/biz/project_budget.go
//   internal/server/gql/project_budget.graphql
//   internal/server/gql/project_budget.resolvers.go
// 遵循的 Rules:
//   .agents/rules/biz-services.md
// 注意事项:
//   月份边界必须与部门预算共用 budgetMonthWindow，否则“各部门合计”和列表里的“本月已用”对不上。
//   合计由各行相加，各行来自同一次分组查询；新增归类时不能漏掉任何一行用量。

package biz

import (
	"context"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

const (
	companyCostDepartments         = "departments"
	companyCostArchivedDepartments = "archived_departments"
	companyCostDeletedDepartments  = "deleted_departments"
	companyCostTokenDiagnosis      = "token_diagnosis"
	companyCostChannelTest         = "channel_test"
	companyCostOther               = "other"
)

// companyCostKinds lists every line in display order; the value tells whether an empty line is kept.
var companyCostKinds = []lo.Entry[string, bool]{
	{Key: companyCostDepartments, Value: true},
	{Key: companyCostArchivedDepartments},
	{Key: companyCostDeletedDepartments},
	{Key: companyCostTokenDiagnosis, Value: true},
	{Key: companyCostChannelTest, Value: true},
	{Key: companyCostOther},
}

// CompanyCostLine is one category of a company's spend this month.
type CompanyCostLine struct {
	Kind          string
	Cost          float64
	UnpricedCount int
}

// CompanyMonthCosts is a company's spend this month; the total is the sum of the lines.
type CompanyMonthCosts struct {
	Lines         []CompanyCostLine
	TotalCost     float64
	UnpricedCount int
}

type companyCostRow struct {
	ProjectID     int             `json:"project_id"`
	Source        usagelog.Source `json:"source"`
	Cost          float64         `json:"cost"`
	UnpricedCount int             `json:"unpriced_count"`
}

type companyCostData struct {
	rows     []companyCostRow
	projects map[int]*ent.Project
}

// CompanyMonthCosts breaks down the current company's spend of this month.
func (s *ProjectService) CompanyMonthCosts(ctx context.Context, loc *time.Location) (*CompanyMonthCosts, error) {
	return s.companyMonthCostsAt(ctx, xtime.UTCNow(), loc)
}

func (s *ProjectService) companyMonthCostsAt(ctx context.Context, now time.Time, loc *time.Location) (*CompanyMonthCosts, error) {
	if _, err := s.requireCompanyCostViewer(ctx); err != nil {
		return nil, err
	}

	start, end, err := budgetMonthWindow(now, loc)
	if err != nil {
		return nil, err
	}

	client := s.entFromContext(ctx)

	data, err := authz.RunAsHostInCompany(ctx, client, "company-month-costs", func(hostCtx context.Context) (*companyCostData, error) {
		return loadCompanyCosts(hostCtx, client, start, end)
	})
	if err != nil {
		return nil, err
	}

	byKind := make(map[string]CompanyCostLine)

	for _, row := range data.rows {
		kind := companyCostKind(row, data.projects)
		line := byKind[kind]
		line.Cost += row.Cost
		line.UnpricedCount += row.UnpricedCount
		byKind[kind] = line
	}

	out := &CompanyMonthCosts{}

	for _, kind := range companyCostKinds {
		line, used := byKind[kind.Key]
		if !used && !kind.Value {
			continue
		}

		line.Kind = kind.Key
		out.Lines = append(out.Lines, line)
		out.TotalCost += line.Cost
		out.UnpricedCount += line.UnpricedCount
	}

	return out, nil
}

// loadCompanyCosts expects a context that is limited to one company.
func loadCompanyCosts(ctx context.Context, client *ent.Client, start, end time.Time) (*companyCostData, error) {
	data := &companyCostData{}

	err := client.UsageLog.Query().
		Where(usagelog.CreatedAtGTE(start), usagelog.CreatedAtLT(end)).
		Modify(func(sel *sql.Selector) {
			cost := sel.C(usagelog.FieldTotalCost)
			sel.Select(
				sql.As(sel.C(usagelog.FieldProjectID), "project_id"),
				sql.As(sel.C(usagelog.FieldSource), "source"),
				sql.As(fmt.Sprintf("COALESCE(SUM(%s), 0)", cost), "cost"),
				sql.As(fmt.Sprintf("SUM(CASE WHEN %s IS NULL THEN 1 ELSE 0 END)", cost), "unpriced_count"),
			).GroupBy(sel.C(usagelog.FieldProjectID), sel.C(usagelog.FieldSource))
		}).
		Scan(ctx, &data.rows)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate company spend: %w", err)
	}

	ids := lo.Uniq(lo.FilterMap(data.rows, func(r companyCostRow, _ int) (int, bool) { return r.ProjectID, r.ProjectID != 0 }))

	projects, err := client.Project.Query().Where(project.IDIn(ids...)).
		Select(project.FieldID, project.FieldStatus, project.FieldDeletedAt).
		All(schematype.SkipSoftDelete(ctx))
	if err != nil {
		return nil, fmt.Errorf("failed to load departments of company spend: %w", err)
	}

	data.projects = lo.KeyBy(projects, func(p *ent.Project) int { return p.ID })

	return data, nil
}

func companyCostKind(row companyCostRow, projects map[int]*ent.Project) string {
	if row.ProjectID == 0 {
		switch row.Source {
		case usagelog.SourceAiAdvisor:
			return companyCostTokenDiagnosis
		case usagelog.SourceTest:
			return companyCostChannelTest
		default:
			return companyCostOther
		}
	}

	p := projects[row.ProjectID]

	switch {
	case p == nil:
		return companyCostOther
	case p.DeletedAt != 0:
		return companyCostDeletedDepartments
	case p.Status == project.StatusArchived:
		return companyCostArchivedDepartments
	default:
		return companyCostDepartments
	}
}
