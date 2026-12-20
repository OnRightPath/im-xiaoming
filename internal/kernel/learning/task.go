package learning

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	legacyRubric = "relations-v1"
	rubric       = "relations-v2"
)

type Topic struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Statement     string   `json:"statement"`
	Prerequisites []string `json:"prerequisites,omitempty"`
	Contrast      string   `json:"contrast"`
}

var topics = []Topic{
	{"fields", "字段数量", "记录有几个位置取决于格式。读数重复不会合并位置。", nil, "按位置计数与按不同取值计数"},
	{"axes", "轴与位置", "每一位的含义由接口约定，长度取该轴可选位置的数量。", nil, "按约定排列与沿用固定顺序"},
	{"compose", "独立修改输入", "先判断需求改变了什么，再把变化放到约定的位置。", []string{"fields", "axes"}, "按需求改变形状与照抄旧形状"},
	{"boundary", "适用边界", "单位换算只改读数，新增独立测量才会增加记录项。", []string{"compose"}, "改变数值与改变记录结构"},
	{"transfer", "换情境应用", "换表示时先找出实际的分组和顺序。", []string{"compose", "boundary"}, "按新接口推导与套用上例排列"},
	{"cause", "因果与相关", "仅有共同变化时，需要排除其他能解释差异的因素。", nil, "识别替代解释与把相关当成因果"},
	{"control", "辨认验证方法", "要区分竞争解释，需要让它们对同一条件给出不同预测。", []string{"cause"}, "能排除混杂与重复观察"},
	{"layout", "分组与索引", "同一通道在文件中的位置取决于实际写入顺序。", []string{"axes"}, "根据分组定位与固定按通道数跳取"},
}

func TopicByID(id string) (Topic, bool) {
	for _, topic := range topics {
		if topic.ID == id {
			return topic, true
		}
	}
	return Topic{}, false
}

type Task struct {
	ID       string   `json:"id"`
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Context  string   `json:"context"`
	Question string   `json:"question"`
	Format   string   `json:"format"`
	Options  []string `json:"options,omitempty"`
	Reason   string   `json:"reason"`
	Strategy string   `json:"strategy"`
	Scene    string   `json:"scene"`
	Version  string   `json:"version"`
}

// Fingerprint ignores option order and task IDs: shuffling the same
// answers does not turn an exposed question into a transfer task.
func (t Task) Fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{t.Version, t.Topic, t.Context, t.Question}, "\x00"))))
}

func (t Task) ComparableFingerprints() []string {
	current := t.Fingerprint()
	if t.Version != rubric {
		return []string{current}
	}
	t.Version = legacyRubric
	return []string{current, t.Fingerprint()}
}

type Exercise struct {
	Task
	Seed        int      `json:"-"`
	Key         []int    `json:"-"`
	Alternative []int    `json:"-"`
	Hints       []string `json:"-"`
	Rationale   string   `json:"-"`
	Indistinct  bool     `json:"-"`
}

type Feedback struct {
	Focus  string `json:"focus,omitempty"`
	Result string `json:"result"`
	Text   string `json:"text"`
}

func (task Exercise) samplesFirst() bool {
	return task.Seed == 1 && task.Strategy == "rotate" || task.Seed > 1 && task.Seed%2 == 1
}

func Build(id, topicID string, seed int, strategy, reason string) (Exercise, error) {
	return buildVersion(id, topicID, seed, strategy, reason, rubric)
}

func buildVersion(id, topicID string, seed int, strategy, reason, version string) (Exercise, error) {
	topic, found := TopicByID(topicID)
	if !found || seed < 0 || seed > 999999 {
		return Exercise{}, errors.New("找不到这道练习的版本")
	}
	task := Exercise{Task: Task{ID: id, Topic: topicID, Title: topic.Title, Version: version, Strategy: strategy, Reason: reason, Format: "shape", Scene: "传感器"}, Seed: seed}
	quantitySeed := seed
	if topicID == "axes" {
		quantitySeed >>= 1 // paired seeds vary the interface alone
	}
	devices, count := 6+quantitySeed%11, 20+(quantitySeed/11)%80
	if seed <= 1 {
		devices, count = 6, 5
	}
	switch topicID {
	case "fields":
		columns := []string{"气温", "湿度", "风速", "气压", "雨量"}
		width := 3 + seed%3
		task.Scene = "气象记录"
		task.Format = "number"
		values := make([]string, width)
		for index, name := range columns[:width] {
			values[index] = fmt.Sprintf("%s %d", name, 8+(seed/3)%50)
		}
		task.Context = "每次各填一栏。今天的一行是「" + strings.Join(values, "，") + "」。"
		task.Question = "这行记录要预留几个位置？"
		task.Key = []int{width}
		task.Alternative = []int{1}
		task.Hints = []string{"先遮住读数，只看要填写的栏名。", "给每个栏名放一个空格。两个格子写了同一个数，格子会合并吗？"}
		task.Rationale = "要分别填写" + strings.Join(columns[:width], "、") + "。即使数值一样，每栏仍占一个位置。"
	case "axes":
		if seed == 0 {
			devices = 4
			task.Indistinct = true
		}
		task.Context = fmt.Sprintf("4 个通道，%d 台设备，每台采样 %d 次。", devices, count)
		task.Question = "按「通道、设备、次数」填写形状。"
		task.Key = []int{4, devices, count}
		task.Alternative = []int{devices, 4, count}
		task.Hints = []string{"先把每一位指回它的名字，再填数量。", "先填通道数，再填设备数，最后填采样次数。"}
		task.Rationale = "接口把通道放在第一位，设备放在第二位。"
		if task.samplesFirst() {
			task.Question = "按「次数、通道、设备」填写形状。"
			task.Key = []int{count, 4, devices}
			task.Alternative = []int{4, devices, count}
			task.Hints[1] = "第一位填采样次数。剩下的两位按通道、设备排。"
			task.Rationale = "同一批数据换了接口。第一位由采样次数决定，设备数现在写在末位。"
		}
	case "layout":
		width := 3 + (seed/2)%16
		task.Scene = "读取文件"
		task.Context = fmt.Sprintf("传感器有 %d 路，每路采样两次。文件按通道写入，先写完第 1 路的两次，再写第 2 路的两次，依此类推。", width)
		task.Question = "从 1 开始数，第 2 路的两次读数在第几项？按从小到大填两个数。"
		task.Key = []int{3, 4}
		task.Alternative = []int{2, 2 + width}
		task.Hints = []string{"试着给前四个位置分别标上通道号。", "第一路先占两个位置，下一路从哪里开始？"}
		task.Rationale = "每一路连续占两个位置。第 1 路用掉前两项，接下来两项才是第 2 路。"
		if seed%2 == 1 {
			task.Context = fmt.Sprintf("传感器有 %d 路，每路采样两次。文件按采样轮次写入，每轮按通道号从小到大各写一次。", width)
			task.Key = slices.Clone(task.Alternative)
			task.Hints = []string{"给第一轮的最后一项做个记号。", "每轮的第 2 项属于第 2 路。第二轮从哪一项开始？"}
			task.Rationale = "每轮占用的位置数等于通道数。取两轮各自的第 2 项。"
		}
		if version == rubric {
			target := 2 + (seed/32)%(width-1)
			task.Question = fmt.Sprintf("从 1 开始数，第 %d 路的两次读数在第几项？按从小到大填两个数。", target)
			if seed%2 == 0 {
				task.Key = []int{2*target - 1, 2 * target}
				task.Alternative = []int{target, target + width}
				task.Hints = []string{"试着给文件中的位置分别标上通道号。", "每一路先连续占两个位置。找到前面几路占了多少项。"}
				task.Rationale = "每一路连续占两个位置。先数完目标通道之前的各路，再取接下来的两项。"
			} else {
				task.Key = []int{target, target + width}
				task.Alternative = slices.Clone(task.Key)
				task.Hints = []string{"给第一轮的最后一项做个记号。", "每轮按通道号依次写入，第二轮从哪里开始？"}
				task.Rationale = "每轮占用的位置数等于通道数。按题中的通道号取两轮各自的一项。"
			}
		}
	case "compose", "boundary":
		task.Scene = "修改管线"
		task.Context = fmt.Sprintf("load(通道, 设备, 次数) 目前接收 [3,%d,%d]。每次分别记录红、绿、蓝光强。", devices, count)
		task.Hints = []string{"先找需求改变的是读数，还是要填写的项目。", "只看一次采样，数一下修改前后分别要填写几栏。"}
		changesChannel := topicID == "compose"
		if version == rubric {
			task.Title = "判断输入形状"
			changesChannel = changesChannel == (seed%2 == 0)
		}
		if changesChannel {
			task.Question = "这次要同时记录红外光强。写出新的输入形状。"
			task.Key = []int{4, devices, count}
			task.Alternative = []int{3, devices, count}
			task.Rationale = "一次采样增加一栏，所以只把通道数从 3 改成 4。"
		} else {
			task.Question = "红光的读数从瓦换成毫瓦。写出新的输入形状。"
			task.Key = []int{3, devices, count}
			task.Alternative = []int{4, devices, count}
			task.Rationale = "换算单位改变了读数。每次仍填三栏，三个轴都没有增减位置。"
		}
	case "transfer":
		task.Scene = "仓库数据"
		task.Context = fmt.Sprintf("仓库每天盘点 %d 次，%d 个货架分别记下入库量和出库量。接口为 store(盘点次数, 记录项, 货架)。", count, devices)
		task.Question = "现在还要分别记录破损量。传给这个接口的三个数怎么写？"
		task.Key = []int{count, 3, devices}
		task.Alternative = []int{3, devices, count}
		task.Hints = []string{"先找一个货架在一次盘点时要填哪些数。", "记录项在第二位。第一位和末位从接口约定里找。"}
		task.Rationale = "一次盘点需记录入库、出库、破损三个数量。记录项在中间，两侧是盘点次数和货架数。"
	case "cause", "control":
		task.Format = "choice"
		task.Scene = "阅读研究"
		task.Context = "学生自己决定要不要参加复习课。参加者在期末考中的平均分较高。"
		task.Question = "哪一项最能解释为什么还不能确定是复习课提高了成绩？"
		task.Options = []string{"参加者本来就可能更愿意投入时间", "参加者的平均分较高", "这次考试有分数"}
		task.Hints = []string{"参加与否是怎样决定的？", "想想有没有一个因素会同时影响选择和成绩。"}
		task.Rationale = "投入意愿可能同时影响参加复习课和成绩。这个观察没有排除它。"
		if topicID == "control" {
			task.Scene = "白板设计"
			task.Context = "看保留定义版白板的人比看原版的人少翻页。有人认为只是查找更方便，也有人认为推导学得更好。"
			task.Question = "为了区分这两种解释，随机分组并给相同学习时间后，最值得补做哪一步？"
			task.Options = []string{"给两组相同资料，测一道没见过的推导题", "继续记录翻页数", "只询问新版本是否好看"}
			task.Hints = []string{"两种解释都能预测翻页变少。", "要测不用原来的版式，还能不能做出推导。"}
			task.Rationale = "在相同资料下做新推导，更能区分方便查找与迁移。单次表现仍不足以确认因果。"
		}
		if seed%2 == 1 {
			if topicID == "cause" {
				task.Scene = "开发工具"
				task.Context = "团队自由选用代码检查工具。使用工具的团队，交付后报告的缺陷更少。"
				task.Question = "哪一项会让我们不能仅凭这个观察断定工具减少了缺陷？"
				task.Options = []string{"重视质量的团队更常用工具，也做更多人工审查", "使用工具的团队报告的缺陷更少", "工具可以在电脑上运行"}
				task.Hints = []string{"各团队选择工具之前，有哪些差异？", "找一个既影响选择，又能影响缺陷数的因素。"}
				task.Rationale = "质量投入可能同时影响工具选择和缺陷数。观察到的差异也可能来自人工审查。"
			} else {
				task.Scene = "地图导航"
				task.Context = "使用新导航的人更快到达目的地。可能是实时提示更清楚，也可能是他们学会了辨认地标。"
				task.Question = "随机分组并安排同样长的练习后，哪一步最能区分两种解释？"
				task.Options = []string{"关闭两组的实时提示，让他们从新起点借助地标找路", "继续开着导航记录用时", "只问他们喜不喜欢界面"}
				task.Hints = []string{"有提示时，两种解释都能预测更快到达。", "想想如何在不提供实时提示时检查地标辨认。"}
				task.Rationale = "撤掉实时提示并改变起点，可以观察地标知识能否用于新路线。"
			}
		}
		shift := seed % len(task.Options)
		task.Options = append(slices.Clone(task.Options[shift:]), task.Options[:shift]...)
		task.Key = []int{(len(task.Options)-shift)%len(task.Options) + 1}
	}
	return task, nil
}

func (task Exercise) Solution() string {
	if task.Format == "choice" {
		return task.Options[task.Key[0]-1]
	}
	if len(task.Key) == 1 {
		return strconv.Itoa(task.Key[0])
	}
	return "[" + strings.Join(strings.Fields(strings.Trim(fmt.Sprint(task.Key), "[]")), ", ") + "]"
}

// A permutation is evidence about this answer's order. It cannot establish
// independent counting, nor distinguish a misunderstanding from a typo.
func (t Exercise) mismatch(values []int) string {
	if t.Topic != "compose" || t.Version != rubric || len(t.Key) != 3 {
		return ""
	}
	if slices.Equal(values, t.Alternative) {
		return "fields"
	}
	key := slices.Clone(t.Key)
	slices.Sort(key)
	values = slices.Clone(values)
	slices.Sort(values)
	if slices.Equal(key, values) && key[0] != key[1] && key[1] != key[2] {
		return "axes"
	}
	return ""
}

func (task Exercise) Check(raw string) (string, Feedback, error) {
	clean := strings.TrimSpace(raw)
	for _, pair := range [][2]string{{"[", "]"}, {"(", ")"}, {"（", "）"}, {"【", "】"}} {
		if strings.HasPrefix(clean, pair[0]) && strings.HasSuffix(clean, pair[1]) {
			clean = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(clean, pair[0]), pair[1]))
			break
		}
	}
	clean = strings.NewReplacer("，", ",", "、", ",", "×", ",", "＊", ",", "* ", ",", "*", ",", "x", ",", "X", ",").Replace(clean)
	parts := strings.Fields(clean)
	if strings.Contains(clean, ",") {
		parts = strings.Split(clean, ",")
	}
	invalid := errors.New("请按题目填入数量，多个数可以用逗号分开")
	if len(parts) != len(task.Key) {
		return "", Feedback{}, invalid
	}
	values := make([]int, len(parts))
	display := make([]string, len(parts))
	for index, part := range parts {
		number, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || number < 0 || number > 9999999 {
			return "", Feedback{}, invalid
		}
		values[index] = number
		display[index] = strconv.Itoa(number)
	}
	answer := strings.Join(display, ", ")
	if task.Format == "choice" {
		if values[0] < 1 || values[0] > len(task.Options) {
			return "", Feedback{}, invalid
		}
		answer = task.Options[values[0]-1]
	}
	if slices.Equal(values, task.Key) {
		if task.Topic == "layout" && slices.Equal(task.Key, task.Alternative) {
			return answer, Feedback{Result: "ambiguous", Text: "按轮次写入时，按分组找位置和固定隔几项取数都能答对。换成按通道写入，再看两种方法是否还一样。"}, nil
		}
		if task.Indistinct {
			return answer, Feedback{Result: "ambiguous", Text: "前两项都是 4，交换位置也一样。只改设备数再试一次。"}, nil
		}
		if task.Format == "choice" {
			return answer, Feedback{Result: "recognition", Text: task.Rationale + " 这次只检验了能否从选项中辨认。"}, nil
		}
		return answer, Feedback{Result: "correct", Text: task.Rationale}, nil
	}
	if task.Format == "choice" {
		return answer, Feedback{Result: "conflict", Text: task.Hints[0]}, nil
	}
	if task.Format == "number" {
		return answer, Feedback{Result: "conflict", Text: "先核对数的是要填的位置，还是出现了几种不同的读数。"}, nil
	}
	for index, value := range values {
		if value != task.Key[index] {
			if task.Topic == "axes" {
				names := []string{"通道", "设备", "采样次数"}
				if task.samplesFirst() {
					names = []string{"采样次数", "通道", "设备"}
				}
				return answer, Feedback{Result: "conflict", Text: fmt.Sprintf("先看第 %d 位。你填了 %d，这里对应的是%s。再找一下它的数量。", index+1, value, names[index])}, nil
			}
			return answer, Feedback{Result: "conflict", Focus: task.mismatch(values), Text: fmt.Sprintf("先看第 %d 位。你填了 %d。%s", index+1, value, task.Hints[0])}, nil
		}
	}
	return "", Feedback{}, invalid
}
