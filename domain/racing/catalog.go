package racing

// Trait describes an immutable trainer trait. Effects are applied in a later phase.
type Trait struct {
	ID          string
	Name        string
	Description string
	Positive    bool
	Conflicts   []string
}

// Traits returns the initial trainer-trait catalog, including its documented effects.
func Traits() []Trait {
	return traitsV1()
}

func traitsV1() []Trait {
	return []Trait{
		{"heavy_use", "使い詰め", "短間隔時に標準調子分布", true, []string{"overtraining"}},
		{"fresh", "鉄砲駆け", "長間隔時に標準調子分布", true, []string{"poor_rest"}},
		{"conditioning", "仕上げ上手", "普通から好調へ8ポイント", true, nil},
		{"adjustment", "調整巧者", "絶不調確率半減分を普通へ", true, nil},
		{"improves", "叩き良化", "短間隔時に普通から好調へ10ポイント", true, []string{"overtraining"}},
		{"gate", "ゲート調教", "出遅れ確率×0.65", true, []string{"bad_gate"}},
		{"recovery", "二の脚", "復帰判定+8", true, nil},
		{"settling", "折り合い重視", "掛かり追加消耗×0.5", true, nil},
		{"front", "ハナへの執着", "逃げ脱落条件5点緩和", true, nil},
		{"position", "位置取り巧者", "序盤+3", true, nil},
		{"energy", "省エネ調教", "中盤消耗8%軽減", true, nil},
		{"pace", "ペース順応", "不利ペース追加消耗半減", true, []string{"poor_pace"}},
		{"wet", "道悪仕上げ", "道悪適性一時+1", true, []string{"poor_wet"}},
		{"rough", "悪路調教", "道悪追加消耗30%軽減", true, nil},
		{"distance", "距離克服", "負距離適性による追加消耗20%軽減", true, nil},
		{"finish", "末脚重視", "直線+5", true, nil},
		{"timing", "仕掛けの名手", "適切な仕掛け確率+15ポイント", true, []string{"early"}},
		{"fighting", "勝負根性", "競り合い+3", true, nil},
		{"tenacity", "最後まで諦めない", "疲労減点×0.8", true, nil},
		{"hill", "坂路調教", "坂追加消耗×0.7", true, nil},
		{"overtraining", "過剰調教", "短間隔時に普通から不調へ10ポイント", false, []string{"heavy_use", "improves"}},
		{"poor_rest", "休養下手", "長間隔時に普通から不調へ10ポイント", false, []string{"fresh"}},
		{"erratic", "仕上げムラ", "普通から絶好調・絶不調へ各5ポイント", false, nil},
		{"bad_gate", "ゲート難", "出遅れ×1.5", false, []string{"gate"}},
		{"forceful", "強引な位置取り", "復帰追加消耗×1.3", false, nil},
		{"difficult", "折り合い難", "掛かり確率×1.5", false, nil},
		{"poor_pace", "消耗戦に弱い", "ハイペース追加消耗×1.3", false, []string{"pace"}},
		{"poor_wet", "道悪調整難", "道悪適性一時−1", false, []string{"wet"}},
		{"early", "早仕掛け癖", "早仕掛け確率+15ポイント", false, []string{"timing"}},
		{"weak_finish", "詰めの甘さ", "ゴール前−5", false, nil},
	}
}

// Courses returns the six static turf venues and their valid distances in metres.
func Courses() []Course {
	return coursesV1()
}

func coursesV1() []Course {
	return []Course{
		{1, "連邦競馬場", "left", 550, "gentle", "straight_weak", []int{1400, 1600, 1800, 2000, 2400, 3200}},
		{2, "皇国競馬場", "right", 400, "normal", "finish_strong", []int{1200, 1600, 2000, 2200, 2500, 3600}},
		{3, "八洲競馬場", "right", 280, "sharp", "flat", []int{1200, 1800, 2000, 2600}},
		{4, "アメスト競馬場", "left", 250, "sharp", "flat", []int{1000, 1200, 1600, 1800, 2000}},
		{5, "東亜競馬場", "left", 350, "normal", "flat", []int{1200, 1400, 1600, 1800, 2000, 2400}},
		{6, "東日本競馬場", "right", 450, "normal", "middle_medium", []int{1200, 1400, 1600, 2000, 2200, 2400, 3000, 3200}},
	}
}

func horseNames() []string {
	prefix := []string{"アオイ", "カナタ", "キリノ", "コハク", "シオン", "ソラノ", "ナギサ", "ヒカリ", "ミナモ", "ユウナ"}
	suffix := []string{"アステル", "ウィンド", "カノン", "クレスト", "セイル", "ツバサ", "ノヴァ", "ハヤテ", "フレア", "ルミナ"}
	names := make([]string, 0, len(prefix)*len(suffix))
	for _, p := range prefix {
		for _, s := range suffix {
			names = append(names, p+s)
		}
	}
	return names
}

func trainerNames() []string {
	return []string{"青葉誠", "朝霧優", "天野光", "石野奏", "泉遥", "一ノ瀬匠", "上原律", "大原翠", "岡野翼", "神谷楓", "桐谷蓮", "久遠翔", "小泉葵", "小野寺凛", "佐倉望", "篠原湊", "白石悠", "杉浦響", "高瀬蒼", "立花澪", "月野陸", "中原晶", "成瀬空", "西野環", "野々村朔", "花村千尋", "東雲結", "水野薫", "森川陽", "若林遼"}
}
