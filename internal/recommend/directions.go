package recommend

import (
	"strings"
	"unicode"

	"hustorbit-backend/internal/textmatch"
)

// A family groups related concepts without making them exact synonyms.
// Keep broad labels (设计、工程、建模) out of substring matching.
var families = [][]string{
	{"人工智能", "机器学习", "深度学习", "计算机视觉", "智能体", "大模型", "自然语言处理", "神经网络", "数据挖掘", "ai", "aigc"},
	{"计算机", "算法", "蓝桥杯", "码蹄杯", "c++", "rust", "前端", "后端", "开源", "程序设计", "编程", "软件", "数据结构", "超算", "高性能计算", "hpc", "云计算", "操作系统", "数据库", "python", "java", "acm", "icpc"},
	{"网络安全", "信息安全", "密码学", "网络空间", "ctf"},
	{"数学", "数模", "统计", "数据分析", "概率论", "微积分", "运筹学"},
	{"电子", "硬件", "电赛", "电路", "芯片", "集成电路", "嵌入式", "通信", "信息工程", "单片机", "物联网", "信号处理"},
	{"自动化", "机器人", "自动控制", "智能车", "智能制造", "控制工程", "无人机"},
	{"机械", "机电", "机械制造", "车辆工程", "工业工程", "三维建模"},
	{"土木", "结构设计", "智能建造", "建筑", "桥梁", "岩土", "混凝土", "工程造价", "结构力学"},
	{"交通", "道路", "轨道", "物流", "运输"},
	{"水利", "水电", "水资源", "水工"},
	{"航空", "航天", "飞行器", "无人机", "火箭"},
	{"船舶", "海洋", "航海"},
	{"地质", "测绘", "地理", "遥感", "地球科学"},
	{"能源", "环境", "低碳", "节能", "环保", "新能源", "可持续"},
	{"电气", "电力", "电机", "电网"},
	{"物理", "力学", "光电", "光学", "光子", "激光"},
	{"化学", "化工", "制药"},
	{"材料", "冶金", "金属", "高分子"},
	{"生命科学", "生物", "遗传", "生态", "农业"},
	{"医学", "医疗", "健康", "临床", "公共卫生", "药学", "护理"},
	{"外语", "外国语", "翻译", "口译", "笔译", "语言文学", "外文"},
	{"英语", "英文"}, {"日语", "日文"}, {"德语", "德文"}, {"法语", "法文"}, {"俄语", "俄文"},
	{"经管", "商科", "经济", "金融", "财务", "会计", "商业", "市场营销", "电子商务", "管理学", "工商管理", "企业管理", "投资"},
	{"创新创业", "创业", "创新实践", "商业计划"},
	{"艺术", "视觉传达", "平面设计", "工业设计", "产品设计", "创意设计", "数字媒体", "动画", "绘画", "美术", "广告"},
	{"新闻", "传播", "新媒体", "短视频", "影视", "播音", "摄影"},
	{"人文", "社会科学", "社会学", "历史", "哲学", "汉语言", "中文", "文学", "写作"},
	{"法学", "法律", "模拟法庭"},
	{"音乐", "声乐", "器乐", "歌唱"},
	{"运动会", "体育", "田径", "篮球", "足球"},
	{"职业规划", "就业", "求职", "生涯发展"},
}

// Only one hop is allowed. A neighboring field is weaker evidence than
// an explicit subject in the description. Keys are the first family labels.
var neighboring = map[string][]string{
	"英语": {"外语", "新闻", "人文"},
	"日语": {"外语"}, "德语": {"外语"}, "法语": {"外语"}, "俄语": {"外语"},
	"计算机":  {"人工智能", "网络安全", "数学", "电子", "自动化"},
	"人工智能": {"计算机", "数学", "自动化", "电子"},
	"网络安全": {"计算机", "电子"},
	"数学":   {"计算机", "人工智能", "物理", "经管"},
	"电子":   {"电气", "自动化", "物理", "计算机"},
	"自动化":  {"电子", "机械", "计算机", "电气", "人工智能", "航空"},
	"机械":   {"自动化", "物理", "航空", "船舶", "材料", "交通"},
	"土木":   {"交通", "水利", "地质", "物理", "材料"},
	"交通":   {"土木", "机械", "地质"},
	"水利":   {"能源", "土木", "地质"},
	"航空":   {"物理", "机械", "自动化"},
	"船舶":   {"机械", "物理", "水利"},
	"地质":   {"土木", "水利", "能源"},
	"能源":   {"电气", "水利", "化学", "材料"},
	"电气":   {"电子", "能源", "自动化"},
	"物理":   {"数学", "电子", "机械", "材料"},
	"化学":   {"材料", "生命科学", "能源"},
	"材料":   {"化学", "机械", "物理"},
	"生命科学": {"医学", "化学"},
	"医学":   {"生命科学", "化学"},
	"外语":   {"人文", "新闻"},
	"经管":   {"创新创业", "数学", "交通"},
	"创新创业": {"经管"},
	"艺术":   {"新闻", "人文"},
	"新闻":   {"艺术", "人文", "外语"},
	"人文":   {"外语", "新闻", "法学"},
	"法学":   {"人文"},
}

type subject struct {
	label, key string
	fields     []string
	strength   float64
}

func mentions(text, key string) bool {
	if key == "" {
		return false
	}
	// Short English acronyms must not match fragments such as "ai" in "chair".
	for {
		i := strings.Index(text, key)
		if i < 0 {
			return false
		}
		end := i + len(key)
		letter := func(b byte) bool { return b >= 'a' && b <= 'z' }
		if (i == 0 || !letter(key[0]) || !letter(text[i-1])) && (end == len(text) || !letter(key[len(key)-1]) || !letter(text[end])) {
			return true
		}
		text = text[end:]
	}
}

func makeSubject(label string, strength float64) subject {
	s := subject{label: label, key: textmatch.Normalize(label), strength: strength}
	// Broad interests can match a curated family but never arbitrary substrings.
	switch s.key {
	case "设计":
		s.fields = []string{"艺术"}
	case "运动":
		s.fields = []string{"运动会"}
	}
	for _, words := range families {
		for _, word := range words {
			if mentions(s.key, word) {
				s.fields = append(s.fields, words[0])
				break
			}
		}
	}
	return s
}

type Background struct{ subjects []subject }

// Prepare once per request. Course names and grades never enter public explanations.
func (b *Background) Add(label string, strength float64) {
	s := makeSubject(label, strength)
	if len(s.fields) > 0 {
		b.subjects = append(b.subjects, s)
	}
}

func (s *Student) Prepare() {
	s.major = makeSubject(s.Major, 1)
	s.interests = nil
	for _, label := range s.Interests {
		key := Topic(label)
		switch textmatch.Normalize(key) {
		case "推免", "考研", "出国深造":
			continue
		case "ai":
			key = "人工智能"
		}
		if key != "" {
			s.interests = append(s.interests, makeSubject(key, 1))
		}
	}
}

type direction struct {
	exact              map[string]bool
	title, description string
	fields             map[string]float64
}

func indexDirection(c Competition) direction {
	d := direction{exact: map[string]bool{}, fields: map[string]float64{}}
	add := func(t string, weight float64) string {
		s := makeSubject(t, 1)
		for _, id := range s.fields {
			d.fields[id] = max(d.fields[id], weight)
		}
		return s.key
	}
	for _, t := range c.Topics {
		key := add(Topic(t), .74)
		d.exact[key] = true
		if key == "ai" {
			d.exact["人工智能"] = true
		}
	}
	d.title = add(c.Title, .84)
	d.description = add(c.Description, .56)
	return d
}

func (d direction) affinity(s subject) float64 {
	if s.key == "" {
		return 0
	}
	if d.exact[s.key] {
		return 1
	}
	score := 0.
	// Require a specific phrase or a known concept for text hits.
	specific := s.key != "设计" && s.key != "运动"
	if specific && (len(s.fields) > 0 || len([]rune(s.key)) >= 3 && !strings.ContainsFunc(s.key, unicode.IsPunct)) {
		if mentions(d.title, s.key) {
			return .96
		}
		if mentions(d.description, s.key) {
			score = .81
		}
	}
	for _, id := range s.fields {
		score = max(score, d.fields[id])
		for _, related := range neighboring[id] {
			score = max(score, .48*d.fields[related])
		}
	}
	return score
}

func directionComponents(student Student, c Competition) []component {
	if student.major.key == "" && student.Major != "" || student.interests == nil && len(student.Interests) > 0 {
		student.Prepare()
	}
	d := indexDirection(c)
	interest, major, background := component{id: kindInterest}, component{id: kindMajor}, component{id: kindBackground}
	if len(c.Topics) == 0 {
		interest.unverif = []string{"比赛方向待核实"}
	}
	if len(c.Topics) > 0 || len(d.fields) > 0 {
		interest.known = len(student.interests) > 0
		best := ""
		for _, s := range student.interests {
			if v := d.affinity(s); v > interest.score {
				interest.score = v
				best = s.label
			}
		}
		if interest.score == 1 {
			interest.matches = []string{"匹配" + best + "兴趣"}
		} else if interest.score > 0 && interest.score < .5 {
			interest.matches = []string{"与" + best + "兴趣有一定交叉"}
		} else if interest.score > 0 {
			interest.matches = []string{"与" + best + "兴趣方向相关"}
		}
		major.score = d.affinity(student.major)
		major.known = len(student.major.fields) > 0 || major.score > 0
		if major.known && interest.known && major.score == 0 && interest.score == 0 {
			major.caveats = []string{"暂未发现与专业或兴趣直接相关的方向"}
		}
		if major.score > 0 && major.score < .5 {
			major.matches = []string{"与" + student.Major + "专业有一定交叉"}
		} else if major.score > 0 {
			major.matches = []string{"与" + student.Major + "专业相关"}
		}
		for _, s := range student.Background.subjects {
			// Only direct evidence counts as experience, never an adjacent field.
			if v := d.affinity(s); v >= .5 {
				background.score = max(background.score, .55+.45*v*s.strength)
			}
		}
		// Absence of a related record is not evidence of low ability.
		background.known = background.score > 0
		if background.known {
			background.matches = []string{"已有相关课程或竞赛经历"}
		}
	}
	return []component{interest, major, background}
}
