package bots

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/pixelart"
)

// What a bot's face shows of how it feels. The words and emoji are Alma's
// (MascotCue and AlmaVitals), without the suggestive ones.

type feelingCue struct {
	mood  pixelart.BotMood
	emoji []string
	words []string
}

var feelingCues = []feelingCue{
	{pixelart.BotShy, []string{"😳", "☺️", "😊", "🙈"},
		[]string{"害羞", "脸红", "被夸", "好可爱", "真可爱", "你真好", "夸我", "真棒", "好厉害", "太厉害", "谢谢你", "辛苦了", "you're cute", "so cute", "thank you so much", "you're amazing", "good job", "well done"}},
	{pixelart.BotLoving, []string{"❤️", "💕", "💞", "💖", "🥰", "😘", "💘"},
		[]string{"爱你", "我爱", "爱情", "恋爱", "心动", "亲亲", "抱抱", "么么哒", "love you", "in love", "kiss", "hugs"}},
	{pixelart.BotFond, []string{"💗", "👍🏻", "🫶", "💓"},
		[]string{"喜欢你", "喜欢", "好喜欢", "超喜欢", "i like", "like it", "love it", "fond of"}},
	{pixelart.BotSmitten, []string{"😍", "🤩"},
		[]string{"痴迷", "着迷", "迷上", "沉迷", "入迷", "上头", "太美", "好美", "绝美", "obsessed", "smitten", "gorgeous", "stunning"}},
	{pixelart.BotCrying, []string{"😭"},
		[]string{"爆哭", "大哭", "哭死", "呜呜呜", "哇哇", "泪崩", "破防", "崩溃", "sobbing", "crying", "in tears"}},
	{pixelart.BotWronged, []string{"🥺", "😢", "😞"},
		[]string{"委屈", "冤枉", "不公平", "凭什么", "又怪我", "不是我的错", "受委屈", "呜呜", "unfair", "not my fault", "wronged"}},
	{pixelart.BotHurt, []string{"🤕", "🩹", "🤒", "😣"},
		[]string{"受伤", "好疼", "疼死", "痛死", "摔了", "撞到", "划伤", "流血", "生病", "发烧", "hurt", "ouch", "injur", "painful", "bleeding"}},
	{pixelart.BotExhausted, []string{"😵", "🫠", "😩", "😫"},
		[]string{"疲惫", "精疲力尽", "筋疲力尽", "累死", "累瘫", "身体被掏空", "通宵", "熬夜", "撑不住", "exhausted", "burned out", "burnt out", "drained", "all-nighter"}},
	{pixelart.BotTired, []string{"😪", "🥱", "😮‍💨", "😴", "💤", "🌙", "🛌"},
		[]string{"劳累", "好累", "有点累", "累了", "困了", "好困", "犯困", "困死", "该睡", "睡了", "睡觉", "睡吧", "去睡", "晚安", "哈欠", "加班", "忙了一天", "tired", "sleepy", "go to bed", "bedtime", "good night", "long day", "overtime"}},
	{pixelart.BotAngry, []string{"😠", "😡", "🤬", "💢", "😤"},
		[]string{"生气", "气死", "可恶", "滚", "闭嘴", "笨蛋", "蠢", "垃圾", "废物", "哼", "烦死", "你怎么又", "shut up", "stupid", "idiot", "useless", "angry", "wtf"}},
	{pixelart.BotEmbarrassed, []string{"😅", "🫣", "😓", "🙃", "😬"},
		[]string{"尴尬", "抱歉", "对不起", "不好意思", "我搞错", "我弄错", "是我的错", "翻车", "失误", "说错了", "oops", "my bad", "sorry", "i apologize", "my mistake", "awkward"}},
	{pixelart.BotScared, []string{"😱", "😨", "😰", "👻", "💀"},
		[]string{"害怕", "吓", "恐怖", "可怕", "鬼", "危险", "rm -rf", "格式化", "删库", "全部删除", "不可恢复", "无法恢复", "scary", "terrif", "dangerous", "irreversible", "can't be undone", "cannot be undone"}},
	{pixelart.BotNervous, []string{"😟", "😥", "😖"},
		[]string{"紧张", "着急", "急", "赶紧", "马上", "快点", "来不及", "截止", "deadline", "紧急", "千万别", "小心", "确认一下", "需要你确认", "urgent", "asap", "hurry", "nervous", "careful", "please confirm"}},
	{pixelart.BotRelaxed, []string{"😌", "☕", "🍵", "🛀", "🌿"},
		[]string{"惬意", "放松", "休息", "慢慢来", "不急", "周末", "喝茶", "咖啡", "躺平", "舒服", "悠闲", "relax", "chill", "take it easy", "weekend", "cozy"}},
	{pixelart.BotHappy, []string{"😄", "😁", "🎉", "🥳", "✨", "👍", "✅", "😆", "🤩"},
		[]string{"太好了", "哈哈", "开心", "高兴", "成功", "搞定", "完成了", "好耶", "棒", "恭喜", "nice", "great", "awesome", "yay", "done!", "congrat", "haha"}},
}

// feelingIn is what a line of the conversation makes a bot feel, false when
// nothing in it is about feelings.
func feelingIn(text string) (pixelart.BotMood, bool) {
	if text == "" {
		return pixelart.BotAtRest, false
	}
	lower := strings.ToLower(text)
	best, most := pixelart.BotAtRest, 0
	for _, cue := range feelingCues {
		score := 0
		for _, e := range cue.emoji {
			if strings.Contains(text, e) {
				score += 3
			}
		}
		for _, w := range cue.words {
			if strings.Contains(lower, w) {
				score += 2
			}
		}
		if score > most {
			best, most = cue.mood, score
		}
	}
	return best, most > 0
}

// lingers reports the feelings a reply leaves a bot in until something
// happens.
func lingers(m pixelart.BotMood) bool {
	switch m {
	case pixelart.BotRelaxed, pixelart.BotTired, pixelart.BotExhausted, pixelart.BotCrying, pixelart.BotWronged, pixelart.BotHurt, pixelart.BotSmitten, pixelart.BotLoving:
		return true
	}
	return false
}

// moodFaces is the face of each word a bot has for its mood. A word without
// one is its ordinary self.
var moodFaces = map[string]pixelart.BotMood{
	"happy": pixelart.BotHappy, "excited": pixelart.BotHappy, "playful": pixelart.BotHappy, "proud": pixelart.BotHappy,
	"relaxed": pixelart.BotRelaxed, "calm": pixelart.BotRelaxed, "bored": pixelart.BotRelaxed,
	"fond": pixelart.BotFond, "smitten": pixelart.BotSmitten, "loving": pixelart.BotLoving,
	"shy": pixelart.BotShy, "embarrassed": pixelart.BotEmbarrassed,
	"tired": pixelart.BotTired, "nervous": pixelart.BotNervous, "worried": pixelart.BotNervous, "scared": pixelart.BotScared,
	"sad": pixelart.BotWronged, "wronged": pixelart.BotWronged, "hurt": pixelart.BotHurt,
	"annoyed": pixelart.BotAngry, "angry": pixelart.BotAngry,
}

// lifeFace is how a bot is when nothing goes on: worn out before anything
// else, then a strong feeling, then a little tiredness, then a bright one.
func lifeFace(mood, awake string) (pixelart.BotMood, bool) {
	switch awake {
	case agentproto.BotAsleep:
		return pixelart.BotSleeping, true
	case agentproto.BotSleepy:
		return pixelart.BotTired, true
	}
	face, felt := moodFaces[mood]
	calm := face == pixelart.BotRelaxed || face == pixelart.BotHappy
	if awake == agentproto.BotTired && (!felt || calm) {
		return pixelart.BotTired, true
	}
	return face, felt
}
