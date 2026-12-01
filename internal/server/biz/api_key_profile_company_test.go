// 职责: 验证 API Key profile、profile 模板和部门 profile 保存时，ChannelIDs 只能引用当前公司的渠道。
// 关联文件:
//   internal/server/biz/channel_company.go
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_profile_template.go
//   internal/server/biz/project.go

package biz

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

func TestAPIKeyProfileRejectsForeignChannel(t *testing.T) {
	apiKeyService, client := setupTestAPIKeyService(t, xcache.Config{Mode: xcache.ModeMemory})
	defer apiKeyService.Stop()
	defer client.Close()

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	coA := client.Company.Create().SetName("A").SaveX(seed)
	coB := client.Company.Create().SetName("B").SaveX(seed)
	newChannel := func(name string, companyID int) *ent.Channel {
		return client.Channel.Create().SetName(name).SetType(channel.TypeOpenai).
			SetBaseURL("https://api.openai.com/v1").SetCredentials(objects.ChannelCredentials{APIKey: "k"}).
			SetSupportedModels([]string{"gpt-4o"}).SetDefaultTestModel("gpt-4o").
			SetCompanyID(companyID).SaveX(seed)
	}
	chA := newChannel("a", coA.ID)
	chB := newChannel("b", coB.ID)

	proj := client.Project.Create().SetName(uuid.NewString()).SetStatus(project.StatusActive).
		SetCompanyID(coA.ID).SaveX(seed)
	key := client.APIKey.Create().SetName("k").SetKey("ah-" + uuid.NewString()).
		SetProjectID(proj.ID).SaveX(seed)

	ctxA := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: coA.ID})

	keyProfiles := func(channelIDs ...int) objects.APIKeyProfiles {
		return objects.APIKeyProfiles{
			ActiveProfile: "p",
			Profiles:      []objects.APIKeyProfile{{Name: "p", ChannelIDs: channelIDs}},
		}
	}

	t.Run("api key profile", func(t *testing.T) {
		_, err := apiKeyService.UpdateAPIKeyProfiles(ctxA, key.ID, keyProfiles(chA.ID, chB.ID))
		require.ErrorContains(t, err, "permission denied")

		_, err = apiKeyService.UpdateAPIKeyProfiles(ctxA, key.ID, keyProfiles(chA.ID))
		require.NoError(t, err)
	})

	t.Run("api key profile without company context", func(t *testing.T) {
		_, err := apiKeyService.UpdateAPIKeyProfiles(seed, key.ID, keyProfiles(chA.ID))
		require.ErrorContains(t, err, "permission denied")
	})

	t.Run("profile template", func(t *testing.T) {
		templates := NewAPIKeyProfileTemplateService(APIKeyProfileTemplateServiceParams{Ent: client})

		_, err := templates.CreateTemplate(ctxA, ent.CreateAPIKeyProfileTemplateInput{Name: "bad", ProjectID: proj.ID},
			&objects.APIKeyProfile{ChannelIDs: []int{chB.ID}})
		require.ErrorContains(t, err, "permission denied")

		tpl, err := templates.CreateTemplate(ctxA, ent.CreateAPIKeyProfileTemplateInput{Name: "good", ProjectID: proj.ID},
			&objects.APIKeyProfile{ChannelIDs: []int{chA.ID}})
		require.NoError(t, err)

		_, err = templates.UpdateTemplate(ctxA, tpl.ID, ent.UpdateAPIKeyProfileTemplateInput{},
			&objects.APIKeyProfile{ChannelIDs: []int{chB.ID}})
		require.ErrorContains(t, err, "permission denied")

		_, err = templates.UpdateTemplate(ctxA, tpl.ID, ent.UpdateAPIKeyProfileTemplateInput{},
			&objects.APIKeyProfile{ChannelIDs: []int{chA.ID}})
		require.NoError(t, err)
	})

	t.Run("project profile", func(t *testing.T) {
		projects := &ProjectService{AbstractService: &AbstractService{db: client}, ProjectCache: xcache.NewFromConfig[xcache.Entry[ent.Project]](xcache.Config{Mode: xcache.ModeMemory})}
		profiles := func(channelIDs ...int) objects.ProjectProfiles {
			return objects.ProjectProfiles{
				ActiveProfile: "p",
				Profiles:      []objects.ProjectProfile{{Name: "p", ChannelIDs: channelIDs}},
			}
		}

		_, err := projects.UpdateProjectProfiles(ctxA, proj.ID, profiles(chB.ID))
		require.ErrorContains(t, err, "permission denied")

		_, err = projects.UpdateProjectProfiles(ctxA, proj.ID, profiles(chA.ID))
		require.NoError(t, err)
	})
}
