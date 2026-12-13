package privacy

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Span represents a detected sensitive span [Start, End) in byte offsets.
type Span struct {
	Start int
	End   int
	Type  string // PERSON, PHONE, EMAIL, ID_CARD, BANK_CARD, PASSPORT, ADDRESS, SECRET, API_KEY, PRIVATE_KEY
	Text  string
}

var (
	placeholderRe = regexp.MustCompile(`\[\[[A-Z][A-Z0-9_]*_\d+\]\]`)

	pemPrivateKeyRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	jwtRe           = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	apiKeyRe        = regexp.MustCompile(`(?:sk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z\-_]{35}|xox[baprs]-[A-Za-z0-9-]{16,})`)

	cnID18Re       = regexp.MustCompile(`[1-8]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx]`)
	cnMobileRe     = regexp.MustCompile(`(?:\+?86[\s-]?)?1[3-9]\d(?:[\s-]?\d{4}){2}`)
	cnLandlineCtx  = regexp.MustCompile(`(?:座机|固话|电话|办公电话|tel|phone)[\s:：为是#]*(0\d{2,3}[-\s]?\d{7,8})`)
	emailRe        = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,12}`)
	bankCardRe     = regexp.MustCompile(`(?:62|4\d|5[1-5]|3[57])(?:\d[\s-]?){14,17}\d`)
	passportCtxRe  = regexp.MustCompile(`(?:护照(?:号|号码)?|passport(?:\s*(?:no|number|#))?)[\s:：#]*([EG]\d{8}|E[A-Z]\d{7}|[A-Z]{1,2}\d{7,8})`)
	labeledIDCtxRe = regexp.MustCompile(`(?:身份证(?:号|号码)?|证件(?:号|号码)?|学号|工号|社保(?:卡)?(?:号|号码)?|医保(?:卡)?(?:号|号码)?|银行卡(?:号|号码)?|微信号|QQ(?:号|号码)?)[\s:：为是#]*([A-Za-z0-9_\-]{5,24})`)
	cnAddressCtxRe = regexp.MustCompile(`(?:家庭住址|居住地址|通讯地址|收货地址|寄件地址|户籍地址|联系地址|住址|地址)[\s:：为是]*([\p{Han}A-Za-z0-9\-－#号楼单元室栋座层区县市省路街巷弄道村镇乡]{6,60})`)

	// Explicit label preceding Chinese name(s), e.g. "我叫张伟", "姓名：李明华", "联系人是王芳、赵敏".
	// Only '、' joins name lists so clause commas ('，') never swallow the next label.
	cnNameLabeledRe = regexp.MustCompile(`(?:真实姓名|姓名|名字|我叫|本人叫|叫我|联系人|收件人|寄件人|申请人|候选人|推荐人|户名|持卡人|签字人|经办人|法定代表人|本人|我是)[\s:：为是叫]*([\p{Han}]{2,4}(?:、[\p{Han}]{2,4})*)`)
	// Honorific-suffixed Chinese name, e.g. "高明华教授", "张伟先生".
	cnNameTitledRe = regexp.MustCompile(`([\p{Han}]{2,4})(?:先生|女士|小姐|教授|博士|医生|律师|主任|院长)`)
)

// Common Chinese single-character surnames (top 220+ covering >97% of population)
// plus common compound surnames.
const cnSingleSurnames = "王李张刘陈杨黄赵吴周徐孙马朱胡郭何高林罗郑梁谢宋唐许韩冯邓曹彭曾萧田董袁潘于蒋蔡余杜叶程苏魏吕丁任沈姚卢姜崔钟谭陆汪范金石廖贾夏韦付方白邹孟熊秦邱江尹薛闫段雷侯龙史陶黎贺顾毛郝龚邵万钱严覃武戴莫孔向汤常康牛温鲁葛岳齐庄焦季舒耿牟关毕聂丛柴申邢倪祁左涂屈饶鲍房阮蓝纪童凌单包裴项祝阮管樊盛华童霍游苗解曲成阮缪颜骆麦涂郁尤"

var cnCompoundSurnames = []string{
	"欧阳", "上官", "司马", "诸葛", "慕容", "东方", "皇甫", "司徒", "令狐", "宇文", "长孙", "端木", "南宫", "轩辕", "独孤", "公孙",
}

var cnNameStopChars = map[rune]bool{
	'的': true, '是': true, '在': true, '了': true, '和': true, '与': true, '及': true, '或': true,
	'有': true, '为': true, '到': true, '从': true, '给': true, '把': true, '被': true, '让': true,
	'对': true, '说': true, '问': true, '看': true, '请': true, '要': true, '会': true, '能': true,
	'这': true, '那': true, '你': true, '我': true, '他': true, '她': true, '它': true, '们': true,
	'不': true, '没': true, '很': true, '也': true, '都': true, '就': true, '还': true, '已': true,
}

var cnNameBlocklist = map[string]bool{
	"小明": true, "程序员": true, "工程师": true, "管理员": true, "开发者": true, "设计师": true,
	"研究生": true, "大学生": true, "本科生": true, "博士生": true, "硕士生": true, "留学生": true,
	"联系人": true, "申请人": true, "负责人": true, "收件人": true, "推荐人": true, "候选人": true,
	"经办人": true, "签字人": true, "中国人": true, "北京人": true, "上海人": true, "成年人": true,
	"手机号": true, "身份证": true, "护照号": true, "银行卡": true, "微信号": true, "用户名": true,
	"产品经理": true, "项目经理": true, "技术总监": true, "财务总监": true, "人工智能": true,
	"老师": true, "同学": true, "朋友": true, "同事": true, "老板": true, "客户": true,
	"高明": true, "文明": true, "明显": true, "明确": true, "明白": true, "长期": true,
	"马上": true, "立刻": true, "经常": true, "正常": true, "通常": true, "非常": true,
}

func isLikelyChineseName(s string) bool {
	runes := []rune(s)
	if len(runes) < 2 || len(runes) > 4 {
		return false
	}
	if cnNameBlocklist[s] {
		return false
	}
	for _, r := range runes {
		if !unicode.Is(unicode.Han, r) || cnNameStopChars[r] {
			return false
		}
	}
	// Check compound surname (3 or 4 chars)
	if len(runes) >= 3 {
		prefix2 := string(runes[:2])
		for _, cs := range cnCompoundSurnames {
			if prefix2 == cs {
				return true
			}
		}
	}
	// Single-char surname normally gives 2-3 char Chinese names
	if len(runes) > 3 {
		return false
	}
	return strings.ContainsRune(cnSingleSurnames, runes[0])
}

// trimChineseNameCandidate trims trailing stop-words/nouns that might be attached
// when a regex greedily captures 3-4 Han chars after a label (e.g. "张伟先生" -> "张伟").
func trimChineseNameCandidate(raw string) string {
	runes := []rune(raw)
	if len(runes) < 2 {
		return ""
	}
	// Strip known trailing boundary words or particles from the right.
	trailingSuffixes := []string{"先生", "女士", "小姐", "老师", "教授", "博士", "医生", "经理", "手机", "电话", "邮箱", "微信", "地址", "住址"}
	for _, suf := range trailingSuffixes {
		if strings.HasSuffix(raw, suf) {
			trimmed := strings.TrimSuffix(raw, suf)
			if isLikelyChineseName(trimmed) {
				return trimmed
			}
		}
	}
	// If the 3rd or 4th char is a stop-char (e.g. "张伟的"), slice before it.
	for i := 2; i < len(runes); i++ {
		if cnNameStopChars[runes[i]] {
			cand := string(runes[:i])
			if isLikelyChineseName(cand) {
				return cand
			}
			return ""
		}
	}
	if isLikelyChineseName(raw) {
		return raw
	}
	// Try 3-char prefix then 2-char prefix if raw was 4 chars like "张伟今年".
	if len(runes) == 4 {
		if c3 := string(runes[:3]); isLikelyChineseName(c3) {
			return c3
		}
		if c2 := string(runes[:2]); isLikelyChineseName(c2) {
			return c2
		}
	}
	return ""
}

func isASCIIWordByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func hasNonAlnumBoundaries(s string, start, end int) bool {
	if start > 0 && isASCIIWordByte(s[start-1]) {
		return false
	}
	if end < len(s) && isASCIIWordByte(s[end]) {
		return false
	}
	return true
}

func isValidChineseID18(id string) bool {
	if len(id) != 18 {
		return false
	}
	prov, err := strconv.Atoi(id[0:2])
	if err != nil || prov < 11 || prov > 82 {
		return false
	}
	year, err1 := strconv.Atoi(id[6:10])
	month, err2 := strconv.Atoi(id[10:12])
	day, err3 := strconv.Atoi(id[12:14])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return false
	}
	weights := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	checkMap := "10X98765432"
	sum := 0
	for i := 0; i < 17; i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
		sum += int(id[i]-'0') * weights[i]
	}
	expected := checkMap[sum%11]
	actual := id[17]
	if actual == 'x' {
		actual = 'X'
	}
	return actual == expected
}

func luhnValid(digits string) bool {
	if len(digits) < 16 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		c := digits[i]
		if c < '0' || c > '9' {
			return false
		}
		n := int(c - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

func digitsOnly(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// DetectDeterministic finds high-confidence PII & secrets:
// Chinese names (context/titled), addresses, 18-digit Resident IDs, mainland mobile/landline,
// emails, bank cards, passports, labeled IDs, API keys, JWTs, and PEM private keys.
// Existing [[TYPE_N]] placeholders are skipped to prevent double-masking.
func DetectDeterministic(text string) []Span {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var reserved [][]int
	if strings.Contains(text, "[[") {
		reserved = placeholderRe.FindAllStringIndex(text, -1)
	}
	overlapsReserved := func(start, end int) bool {
		for _, r := range reserved {
			if start < r[1] && end > r[0] {
				return true
			}
		}
		return false
	}

	var spans []Span
	add := func(start, end int, typ string) {
		if start >= end || overlapsReserved(start, end) {
			return
		}
		spans = append(spans, Span{Start: start, End: end, Type: typ, Text: text[start:end]})
	}

	// 1. PEM private keys
	if strings.Contains(text, "PRIVATE KEY-----") {
		for _, loc := range pemPrivateKeyRe.FindAllStringIndex(text, -1) {
			add(loc[0], loc[1], "PRIVATE_KEY")
		}
	}

	// 2. JWT tokens
	if strings.Contains(text, "eyJ") {
		for _, loc := range jwtRe.FindAllStringIndex(text, -1) {
			if hasNonAlnumBoundaries(text, loc[0], loc[1]) {
				add(loc[0], loc[1], "SECRET")
			}
		}
	}

	// 3. API keys / tokens
	for _, loc := range apiKeyRe.FindAllStringIndex(text, -1) {
		if hasNonAlnumBoundaries(text, loc[0], loc[1]) {
			add(loc[0], loc[1], "API_KEY")
		}
	}

	// 4. Chinese 18-digit Resident ID (checksum-verified)
	for _, loc := range cnID18Re.FindAllStringIndex(text, -1) {
		if !hasNonAlnumBoundaries(text, loc[0], loc[1]) {
			continue
		}
		if isValidChineseID18(text[loc[0]:loc[1]]) {
			add(loc[0], loc[1], "ID_CARD")
		}
	}

	// 5. Email addresses
	if strings.IndexByte(text, '@') >= 0 {
		for _, loc := range emailRe.FindAllStringIndex(text, -1) {
			start, end := loc[0], loc[1]
			if start > 0 && (text[start-1] == '/' || isASCIIWordByte(text[start-1])) {
				continue
			}
			if end < len(text) && isASCIIWordByte(text[end]) {
				continue
			}
			candidate := text[start:end]
			lower := strings.ToLower(candidate)
			if strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") ||
				strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".svg") ||
				strings.HasSuffix(lower, ".webp") || strings.HasSuffix(lower, ".gif") {
				continue
			}
			add(start, end, "EMAIL")
		}
	}

	// 6. Mainland China mobile numbers
	for _, loc := range cnMobileRe.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		if !hasNonAlnumBoundaries(text, start, end) {
			continue
		}
		d := digitsOnly(text[start:end])
		if len(d) == 11 || (len(d) == 13 && strings.HasPrefix(d, "86")) {
			add(start, end, "PHONE")
		}
	}

	// 7. Context-guarded Chinese landlines
	for _, m := range cnLandlineCtx.FindAllStringSubmatchIndex(text, -1) {
		if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] && hasNonAlnumBoundaries(text, m[2], m[3]) {
			add(m[2], m[3], "PHONE")
		}
	}

	// 8. Bank cards (Luhn-verified)
	for _, loc := range bankCardRe.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		if !hasNonAlnumBoundaries(text, start, end) {
			continue
		}
		if luhnValid(digitsOnly(text[start:end])) {
			add(start, end, "BANK_CARD")
		}
	}

	// 9. Passport numbers (context-guarded)
	for _, m := range passportCtxRe.FindAllStringSubmatchIndex(text, -1) {
		if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] && hasNonAlnumBoundaries(text, m[2], m[3]) {
			add(m[2], m[3], "PASSPORT")
		}
	}

	if hasNonASCII(text) {
		// 10. Explicitly labeled IDs (学号/工号/证件号/社保号/微信号/QQ号 etc.)
		for _, m := range labeledIDCtxRe.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] && hasNonAlnumBoundaries(text, m[2], m[3]) {
				add(m[2], m[3], "ID_CARD")
			}
		}

		// 11. Explicitly labeled Chinese addresses
		for _, m := range cnAddressCtxRe.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] {
				addr := text[m[2]:m[3]]
				if utf8.RuneCountInString(addr) >= 6 {
					add(m[2], m[3], "ADDRESS")
				}
			}
		}

		// 12. Context-labeled Chinese names (e.g. "我叫张伟", "联系人：李明华、王芳")
		for _, m := range cnNameLabeledRe.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 || m[2] < 0 || m[3] <= m[2] {
				continue
			}
			group := text[m[2]:m[3]]
			offset := m[2]
			for _, part := range splitKeepingOffsets(group, offset) {
				cand := trimChineseNameCandidate(part.text)
				if cand != "" {
					add(part.start, part.start+len(cand), "PERSON")
				}
			}
		}

		// 13. Honorific-suffixed Chinese names (e.g. "高明华教授", "张伟先生")
		for _, m := range cnNameTitledRe.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 4 || m[2] < 0 || m[3] <= m[2] {
				continue
			}
			raw := text[m[2]:m[3]]
			// Try full match, or suffix of 3 then 2 Han chars (in case a verb preceded it, e.g. "联系高明华教授")
			runes := []rune(raw)
			for l := len(runes); l >= 2; l-- {
				sub := string(runes[len(runes)-l:])
				if isLikelyChineseName(sub) {
					subStart := m[3] - len(sub)
					add(subStart, m[3], "PERSON")
					break
				}
			}
		}
	}

	return resolveOverlaps(spans)
}

type textPart struct {
	start int
	text  string
}

func splitKeepingOffsets(s string, base int) []textPart {
	var parts []textPart
	curStart := -1
	for i, r := range s {
		if r == '、' || r == ',' || r == '，' || unicode.IsSpace(r) {
			if curStart >= 0 {
				parts = append(parts, textPart{start: base + curStart, text: s[curStart:i]})
				curStart = -1
			}
			continue
		}
		if curStart < 0 {
			curStart = i
		}
	}
	if curStart >= 0 {
		parts = append(parts, textPart{start: base + curStart, text: s[curStart:]})
	}
	return parts
}

// resolveOverlaps keeps non-overlapping spans, preferring longer matches and earlier positions.
func resolveOverlaps(spans []Span) []Span {
	if len(spans) <= 1 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return (spans[i].End - spans[i].Start) > (spans[j].End - spans[j].Start)
	})
	out := make([]Span, 0, len(spans))
	lastEnd := -1
	for _, sp := range spans {
		if sp.Start >= lastEnd {
			out = append(out, sp)
			lastEnd = sp.End
		}
	}
	return out
}

// normalizeEntityType maps PasteGuard/GLiNER entity labels to concise canonical tags.
func normalizeEntityType(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, s)
	s = strings.Trim(s, "_")
	switch {
	case s == "":
		return "PII"
	case strings.Contains(s, "PERSON") || s == "NAME" || strings.Contains(s, "FIRST_NAME") || strings.Contains(s, "LAST_NAME"):
		return "PERSON"
	case strings.Contains(s, "PHONE") || strings.Contains(s, "MOBILE"):
		return "PHONE"
	case strings.Contains(s, "EMAIL"):
		return "EMAIL"
	case strings.Contains(s, "CHINESE_ID") || strings.Contains(s, "CN_RESIDENT_ID") || strings.Contains(s, "ID_CARD") || strings.Contains(s, "NATIONAL_ID") || strings.Contains(s, "IDENTITY") || strings.Contains(s, "SSN"):
		return "ID_CARD"
	case strings.Contains(s, "PASSPORT"):
		return "PASSPORT"
	case strings.Contains(s, "CREDIT_CARD") || strings.Contains(s, "BANK") || strings.Contains(s, "IBAN"):
		return "BANK_CARD"
	case strings.Contains(s, "API_KEY"):
		return "API_KEY"
	case strings.Contains(s, "PRIVATE_KEY"):
		return "PRIVATE_KEY"
	case strings.Contains(s, "TOKEN") || strings.Contains(s, "SECRET") || strings.Contains(s, "PASSWORD") || strings.Contains(s, "CONNECTION_STRING"):
		return "SECRET"
	case strings.Contains(s, "ADDRESS") || strings.Contains(s, "STREET") || strings.Contains(s, "LOCATION"):
		return "ADDRESS"
	case strings.Contains(s, "IP_ADDRESS") || s == "IP":
		return "IP"
	default:
		if len(s) > 20 {
			s = s[:20]
		}
		return s
	}
}
