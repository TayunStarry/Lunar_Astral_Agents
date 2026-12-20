package SearchPlanner

// rules_test.go 宿主层搜索意图规则测试（原模型层 search_route 规则迁入宿主后保留的回归）。

import "testing"

func TestClassifySearchIntent(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		pipeline string
		city     string
		minConf  float64
		maxConf  float64
	}{
		{name: "强天气关键词", input: "北京今天天气怎么样", pipeline: PipelineWeather, city: "北京", minConf: 0.9, maxConf: 0.95},
		{name: "实时语境天气", input: "明天会下雨吗", pipeline: PipelineWeather, minConf: 0.9, maxConf: 0.95},
		{name: "弱天气关键词待复核", input: "今天风大吗", pipeline: PipelineWeather, minConf: 0.6, maxConf: 0.7},
		{name: "影视作品不是天气", input: "天气之子电影讲什么", pipeline: PipelineSearch, minConf: 0.8, maxConf: 0.9},
		{name: "知识问答不是天气", input: "为什么下雨", pipeline: PipelineSearch, minConf: 0.75, maxConf: 0.9},
		{name: "数值换算不是天气", input: "100华氏度等于多少摄氏度", pipeline: PipelineSearch, minConf: 0.7, maxConf: 0.8},
		{name: "普通问题默认检索", input: "量子计算最新进展", pipeline: PipelineSearch, minConf: 0.7, maxConf: 0.8},
		{name: "空输入", input: "   ", pipeline: PipelineSearch, minConf: 0, maxConf: 0},
	}
	for _, c := range cases {
		got := classifySearchIntent(c.input, "")
		if got.Pipeline != c.pipeline {
			t.Fatalf("%s: pipeline = %s, want %s", c.name, got.Pipeline, c.pipeline)
		}
		if c.city != "" && got.City != c.city {
			t.Fatalf("%s: city = %q, want %q", c.name, got.City, c.city)
		}
		if got.Confidence < c.minConf || got.Confidence > c.maxConf {
			t.Fatalf("%s: confidence = %v, want [%v,%v]", c.name, got.Confidence, c.minConf, c.maxConf)
		}
	}
}

func TestRulePlanAndReviewGate(t *testing.T) {
	d := rulePlan("北京今天天气怎么样")
	if d.Pipeline != PipelineWeather || d.Query != "北京" || WeatherCity(d) != "北京" {
		t.Fatalf("规则规划结果异常: %+v", d)
	}
	if shouldReviewWithModel(classifySearchIntent("北京今天天气怎么样", "")) {
		t.Fatalf("强天气规则不应触发模型复核")
	}
	if !shouldReviewWithModel(classifySearchIntent("今天风大吗", "")) {
		t.Fatalf("弱天气规则应触发模型复核")
	}
	if shouldReviewWithModel(classifySearchIntent("量子计算最新进展", "")) {
		t.Fatalf("普通检索规则不应触发模型复核")
	}
}