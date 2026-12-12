package recommend

import (
	"strings"
	"testing"
)

func TestDirectionEvidence(t *testing.T) {
	s := Student{Interests: []string{"人工智能"}}
	var previous = 101
	for _, c := range []Competition{
		{Topics: []string{"人工智能"}},
		{Topics: []string{"创新创业"}, Title: "人工智能赛道"},
		{Topics: []string{"机器学习"}},
		{Topics: []string{"创新创业"}, Description: "用计算机视觉分析图像"},
		{Topics: []string{"自动化"}},
		{Topics: []string{"翻译"}, Title: "Chair challenge"},
	} {
		r := Rank(s, c)
		if r.Fit >= previous || r.Coverage != 30 {
			t.Fatalf("direction order or coverage: %+v after %d for %+v", r, previous, c)
		}
		previous = r.Fit
	}
}

func TestMajorAndExperience(t *testing.T) {
	c := Competition{Topics: []string{"结构设计"}}
	civil := Rank(Student{Major: "土木工程"}, c)
	other := Rank(Student{Major: "英语"}, c)
	if civil.Fit <= other.Fit || !strings.Contains(civil.Reason, "土木工程") {
		t.Fatalf("%+v vs %+v", civil, other)
	}
	var s Student
	s.Background.Add("结构力学", .8)
	low := Rank(s, c)
	s.Background.Add("结构力学", 1)
	high := Rank(s, c)
	if high.Fit <= low.Fit || strings.Contains(high.Reason, "结构力学") || high.Coverage != 20 {
		t.Fatalf("%+v vs %+v", high, low)
	}
	if unrelated := Rank(s, Competition{Topics: []string{"英文"}}); unrelated.Coverage != 0 || unrelated.Fit != 50 {
		t.Fatal(unrelated)
	}
}

func TestRecognitionEvidence(t *testing.T) {
	yes, no := true, false
	s := Student{WantsRecommendation: &yes}
	listed := Rank(s, Competition{Recognition: "listed"})
	reference := Rank(s, Competition{Recognition: "reference"})
	unknown := Rank(s, Competition{})
	if listed.Fit <= reference.Fit || reference.Fit <= unknown.Fit || unknown.Coverage != 0 {
		t.Fatal(listed, reference, unknown)
	}
	s.WantsRecommendation = &no
	if r := Rank(s, Competition{Recognition: "listed"}); r.Coverage != 0 || r.Reason != "" {
		t.Fatal(r)
	}
}

func TestProfileInterestOptions(t *testing.T) {
	for _, pair := range [][2]string{{"AI", "人工智能"}, {"硬件", "嵌入式"}, {"设计", "视觉传达"}} {
		r := Rank(Student{Interests: []string{pair[0]}}, Competition{Topics: []string{pair[1]}})
		if r.Fit <= 50 {
			t.Fatal(pair, r)
		}
	}
	r := Rank(Student{Interests: []string{"推免", "出国深造"}}, Competition{Topics: []string{"数学"}})
	if r.Coverage != 0 {
		t.Fatal(r)
	}
}
