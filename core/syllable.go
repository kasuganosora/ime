package imecore

// syllable.go — 标准普通话拼音音节表，另保留常见按键写法 lve/nve 与 din/hm。

import "strings"

// NormalizeSyllable 把词典或输入里可能出现的 ü / u: / 大写归一到按键形式。
func NormalizeSyllable(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "ü", "v")
	s = strings.ReplaceAll(s, "u:", "v")
	return s
}

// IsSyllable 判断规范化后的字符串是否是标准拼音音节。
func IsSyllable(s string) bool {
	return sylSet[NormalizeSyllable(s)]
}

// BaseSyllables 返回标准音节表的只读副本。
func BaseSyllables() []string {
	out := make([]string, len(baseSyllables))
	copy(out, baseSyllables)
	return out
}

// orthographicUmlautSyllables 列出键盘上以 v 代替 ü 输入 j/q/x/y 撮口呼时的正字法等价音节。
var orthographicUmlautSyllables = []string{
	"jv", "jvan", "jve", "jvn",
	"qv", "qvan", "qve", "qvn",
	"xv", "xvan", "xve", "xvn",
	"yv", "yvan", "yve", "yvn",
}

// orthographicUmlautOf 返回零代价的正字法等价音节（如 xve→xue、qvan→quan、lve↔lue）。
func orthographicUmlautOf(s string) string {
	switch s {
	case "jv":
		return "ju"
	case "jvan":
		return "juan"
	case "jve":
		return "jue"
	case "jvn":
		return "jun"
	case "qv":
		return "qu"
	case "qvan":
		return "quan"
	case "qve":
		return "que"
	case "qvn":
		return "qun"
	case "xv":
		return "xu"
	case "xvan":
		return "xuan"
	case "xve":
		return "xue"
	case "xvn":
		return "xun"
	case "yv":
		return "yu"
	case "yvan":
		return "yuan"
	case "yve":
		return "yue"
	case "yvn":
		return "yun"
	case "lve":
		return "lue"
	case "lue":
		return "lve"
	case "nve":
		return "nue"
	case "nue":
		return "nve"
	}
	return ""
}

// orthographicPrefixOf 将 jva/qva/xva/yva 或 jv/qv/xv/yv 等未完成撮口呼前缀映射到标准音节前缀。
func orthographicPrefixOf(s string) string {
	if len(s) >= 2 && (s[0] == 'j' || s[0] == 'q' || s[0] == 'x' || s[0] == 'y') && s[1] == 'v' {
		return string(s[0]) + "u" + s[2:]
	}
	if s == "lv" {
		return "lu"
	}
	if s == "nv" {
		return "nu"
	}
	return ""
}

var baseSyllables = []string{
	"a", "ai", "an", "ang", "ao",
	"ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
	"ca", "cai", "can", "cang", "cao", "ce", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
	"da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "din", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
	"e", "ei", "en", "eng", "er",
	"fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
	"ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
	"ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hm", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
	"ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
	"ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
	"la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
	"ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
	"na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nun", "nuo", "nv", "nve",
	"o", "ou",
	"pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
	"qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
	"ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "rua", "ruan", "rui", "run", "ruo",
	"sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
	"ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
	"wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
	"xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
	"ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
	"za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo",
}
