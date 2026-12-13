package server

import (
	"testing"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/competition"
)

const recognizedCollege = "人工智能与自动化学院"

func rewardPolicy() *academic.Policy {
	return &academic.Policy{
		ID: "pol-aia-2027", College: recognizedCollege, Cohort: 2027, Status: "published",
		RewardSource: &academic.Clause{SourceID: "aia-rewards-2024", SourceURL: "https://example.edu/aia-rules",
			Section: "人工智能与自动化学院奖励加分细则（2024-12-06 版）"},
		RewardNotes: []string{"最终计分以学院审核为准。"},
		RewardRules: []academic.RewardRule{{
			Code: "J8", Name: "全国大学生机器人大赛ROBOMASTER", Summary: "B 类，全国最高奖排名前三位加 3 分",
			CompetitionID: "robomaster-rmuc",
		}},
	}
}

func recognizedEdition(recognitions ...competition.Recognition) competition.Edition {
	return competition.Edition{
		ID: "robomaster-rmuc-2027", CompetitionID: "robomaster-rmuc", Name: "全国大学生机器人大赛 ROBOMASTER",
		Sources:      []competition.Source{{ID: "aia-rewards-2024", Title: "奖励加分细则", Publisher: "人工智能与自动化学院", URL: "https://example.edu/aia-rules"}},
		Recognitions: recognitions,
	}
}

// A curated recognition ending with the same clause code already documents the
// policy row; the synthesized "applicable" item would repeat it on the detail page.
func TestRecognitionItemsSkipsDuplicateForSectionCode(t *testing.T) {
	edition := recognizedEdition(competition.Recognition{
		ID: "aia-2027-j8", College: recognizedCollege, Cohort: 2027, Status: "listed",
		Clause: competition.RecognitionClause{SourceID: "aia-rewards-2024",
			Section: "人工智能与自动化学院奖励加分细则 · J8", Page: 1},
	})
	policy := rewardPolicy()
	scope := recognitionScope{college: recognizedCollege, cohort: 2027, policy: policy}
	for _, history := range []bool{true, false} {
		items := recognitionItems(edition, scope, history)
		if len(items) != 1 {
			t.Fatalf("history=%v: synthesized a duplicate of the curated rule: %+v", history, items)
		}
		if items[0].ID != "aia-2027-j8" || items[0].Status != "listed" || items[0].CompetitionID != edition.ID {
			t.Fatalf("history=%v: kept the wrong item: %+v", history, items[0])
		}
	}
}

// Without a curated recognition for the edition the policy row is still the only
// evidence of the reward, so it must be synthesized as applicable.
func TestRecognitionItemsSynthesizesApplicableWithoutEditionRecognition(t *testing.T) {
	edition := recognizedEdition()
	policy := rewardPolicy()
	items := recognitionItems(edition, recognitionScope{college: recognizedCollege, cohort: 2027, policy: policy}, true)
	if len(items) != 1 {
		t.Fatalf("expected the policy rule to be synthesized: %+v", items)
	}
	item := items[0]
	if item.ID != "pol-aia-2027-j8" || item.Status != "applicable" || item.CompetitionID != edition.ID ||
		item.Clause.SourceID != "aia-rewards-2024" || sectionRuleCode(item.Clause.Section) != "J8" {
		t.Fatalf("unexpected synthesized recognition: %+v", item)
	}
}

// Legacy recognitions without a trailing clause code fall back to matching the
// policy reward source, so the same clause is still not shown twice.
func TestRecognitionItemsSkipsSynthesisForSameSourceWithoutSectionCode(t *testing.T) {
	for _, status := range []string{"listed", "applicable"} {
		edition := recognizedEdition(competition.Recognition{
			ID: "aia-2027-award-table", College: recognizedCollege, Cohort: 2027, Status: status,
			Clause: competition.RecognitionClause{SourceID: "aia-rewards-2024", Section: "专业加分表"},
		})
		items := recognitionItems(edition, recognitionScope{college: recognizedCollege, cohort: 2027, policy: rewardPolicy()}, true)
		if len(items) != 1 || items[0].ID != "aia-2027-award-table" || items[0].Status != status {
			t.Fatalf("%s: duplicated a legacy recognition: %+v", status, items)
		}
	}
}

// An older policy keeps being referenced by a later cohort; both paths expose
// the curated recognition there, so the synthesized reference item is redundant
// too.
func TestRecognitionItemsSkipsDuplicateForReferencedOlderPolicy(t *testing.T) {
	edition := recognizedEdition(competition.Recognition{
		ID: "aia-2027-j8", College: recognizedCollege, Cohort: 2027, Status: "listed",
		Clause: competition.RecognitionClause{SourceID: "aia-rewards-2024",
			Section: "人工智能与自动化学院奖励加分细则 · J8", Page: 1},
	})
	policy := rewardPolicy()
	policy.ReferenceThrough = 2030
	scope := recognitionScope{college: recognizedCollege, cohort: 2028, policy: policy}
	for _, history := range []bool{true, false} {
		items := recognitionItems(edition, scope, history)
		if len(items) != 1 || items[0].ID != "aia-2027-j8" || !items[0].Historical || !items[0].Reference {
			t.Fatalf("history=%v: duplicated the referenced rule: %+v", history, items)
		}
	}
}

// A recognition from a different clause source is a different rule, so the
// policy row must still be synthesized.
func TestRecognitionItemsKeepsSynthesisForOtherClauseSource(t *testing.T) {
	edition := recognizedEdition(competition.Recognition{
		ID: "cs-2027-b14", College: recognizedCollege, Cohort: 2027, Status: "listed",
		Clause: competition.RecognitionClause{SourceID: "cs-rules-2027", Section: "计算机学院奖励加分表 · B14-2"},
	})
	items := recognitionItems(edition, recognitionScope{college: recognizedCollege, cohort: 2027, policy: rewardPolicy()}, true)
	if len(items) != 2 || items[0].Status != "listed" || items[1].Status != "applicable" {
		t.Fatalf("unrelated clause source suppressed the policy rule: %+v", items)
	}
}

func TestSectionRuleCode(t *testing.T) {
	cases := map[string]string{
		"人工智能与自动化学院奖励加分细则 · J8": "J8",
		"计算机学院奖励加分表 · B14-2":    "B14-2",
		"J52":   "J52",
		"专业加分表": "",
		"":      "",
		"附件《奖励加分细则》· 竞赛项目 J1–J52": "J52",
	}
	for section, want := range cases {
		if got := sectionRuleCode(section); got != want {
			t.Fatalf("sectionRuleCode(%q) = %q, want %q", section, got, want)
		}
	}
}
