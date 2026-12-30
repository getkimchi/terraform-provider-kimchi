package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAccMemberCLI_PlanStopsWhenSamePersonMoves(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		initial   string
		rewritten string
	}{
		{
			name:    "single block to for_each",
			initial: oneMemberConfig("ana@example.com", "member"),
			rewritten: `
resource "kimchi_member" "people" {
  for_each = { "ana@example.com" = "member" }
  email    = each.key
  role     = each.value
}
`,
		},
		{
			name: "changed key spelling",
			initial: `
resource "kimchi_member" "people" {
  for_each = { "ana" = "Ana@example.com" }
  email    = each.value
  role     = "member"
}
`,
			rewritten: `
resource "kimchi_member" "people" {
  for_each = { "Ana" = "ANA@example.com" }
  email    = each.value
  role     = "member"
}
`,
		},
		{
			name: "two people swapped between keys",
			initial: `
resource "kimchi_member" "people" {
  for_each = {
    ana = "ana@example.com"
    bea = "bea@example.com"
  }
  email = each.value
  role  = "member"
}
`,
			rewritten: `
resource "kimchi_member" "people" {
  for_each = {
    ana = "bea@example.com"
    bea = "ana@example.com"
  }
  email = each.value
  role  = "member"
}
`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newMemberCLI(t, fake, test.initial)
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			cli.resourceConfig(fake, test.rewritten)
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			normalized := strings.Join(strings.Fields(output), " ")
			if err == nil || !strings.Contains(normalized, memberMoveSummary) {
				t.Fatalf("move plan: %v\n%s", err, output)
			}
			for _, wanted := range []string{"Applying would remove the person from the organization", "renamed or moved", "moved {", "from = kimchi_member.ana", "to = kimchi_member.people", "terraform state mv", "terraform state rm ADDRESS", "Then plan again"} {
				if !strings.Contains(normalized, wanted) {
					t.Errorf("move error lacks %q:\n%s", wanted, output)
				}
			}
			for _, request := range fake.recordedRequests() {
				if request.Method != http.MethodGet {
					t.Fatalf("move plan sent a write: %#v", request)
				}
			}
		})
	}
}

func TestAccMemberCLI_MovedBlockHasNoErrorOrChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, `
moved {
  from = kimchi_member.test
  to   = kimchi_member.people["ana@example.com"]
}

resource "kimchi_member" "people" {
  for_each = { "ana@example.com" = "member" }
  email    = each.key
  role     = each.value
}
`)
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "Plan: 0 to add, 0 to change, 0 to destroy.") || strings.Contains(plan, memberMoveSummary) {
		t.Fatalf("moved-block plan:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
}

func TestAccMemberCLI_DifferentPersonRemovalAndAdditionIsAllowed(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, `
resource "kimchi_member" "ana" {
  email = "ana@example.com"
  role  = "member"
}
resource "kimchi_member" "bea" {
  email = "bea@example.com"
  role  = "member"
}
`)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, `
resource "kimchi_member" "bea" {
  email = "bea@example.com"
  role  = "member"
}
resource "kimchi_member" "carol" {
  email = "carol@example.com"
  role  = "member"
}
`)
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	if !strings.Contains(normalized, "Plan: 1 to add, 0 to change, 1 to destroy.") || strings.Contains(plan, memberMoveSummary) {
		t.Fatalf("different-person plan:\n%s", plan)
	}
}

func TestAccMemberCLI_ExplicitReplacementAndTaintAreNotMoves(t *testing.T) {
	t.Parallel()
	t.Run("email replacement", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.resourceConfig(fake, oneMemberConfig("bea@example.com", "member"))
		plan := cli.mustRun("plan", "-no-color", "-input=false")
		if !strings.Contains(plan, "must be replaced") || strings.Contains(plan, memberMoveSummary) {
			t.Fatalf("email replacement plan:\n%s", plan)
		}
	})
	t.Run("replace active person", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		fake.clearRecordedRequests()
		output := cli.mustRun("apply", "-replace=kimchi_member.test", "-auto-approve", "-no-color", "-input=false")
		if strings.Contains(output, memberMoveSummary) {
			t.Fatalf("forced replacement was treated as a move:\n%s", output)
		}
		if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-ana")); got != 1 {
			t.Fatalf("active-person replacement removal count = %d, want 1", got)
		}
		if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
			t.Fatalf("active-person replacement invitation count = %d, want 1", got)
		}
	})
	t.Run("taint", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.mustRun("taint", "kimchi_member.test")
		output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if strings.Contains(output, memberMoveSummary) {
			t.Fatalf("tainted replacement was treated as a move:\n%s", output)
		}
	})
}

func TestAccMemberCLI_DestroyAfterApplyDoesNotTriggerMoveGuard(t *testing.T) {
	t.Parallel()
	multiplePeople := `
resource "kimchi_member" "people" {
  for_each = {
    "ana@example.com"   = "member"
    "bea@example.com"   = "viewer"
    "carol@example.com" = "member"
  }
  email = each.key
  role  = each.value
}
`
	for _, test := range []struct {
		name      string
		config    string
		noRefresh bool
	}{
		{name: "one person", config: oneMemberConfig("ana@example.com", "member")},
		{name: "one person without refresh", config: oneMemberConfig("ana@example.com", "member"), noRefresh: true},
		{name: "for_each", config: multiplePeople},
		{name: "for_each without refresh", config: multiplePeople, noRefresh: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newMemberCLI(t, fake, test.config)
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			fake.clearRecordedRequests()
			args := []string{"destroy", "-auto-approve", "-no-color", "-input=false"}
			if test.noRefresh {
				args = append(args, "-refresh=false")
			}
			output := cli.mustRun(args...)
			if strings.Contains(output, memberMoveSummary) {
				t.Fatalf("destroy was treated as a move:\n%s", output)
			}
			if got := len(fake.memberOrganization().invitations); got != 0 {
				t.Fatalf("open invitations after destroy = %d, want 0", got)
			}
		})
	}
}
