package interfaces

// 直線で保存済みの事実のみ。従来と同じ区間・馬ID照合、文面選択、
// 表示上限を使い、内部の横位置や相手の馬名を推定しない。
func withStraightRouteEvents(templates map[narrationEventKey][]string) map[narrationEventKey][]string {
	for kind, lines := range map[string][]string{
		"boxed_inside":     {"%s、内で包まれました。", "%sは内で包まれています。"},
		"route_obstructed": {"%sの進路が狭くなります。", "%s、進路が狭くなりました。"},
		"move_out":         {"%s、外に持ち出しました。", "%sは外に持ち出して進路を確保。"},
		"split_pack":       {"%sが馬群を割って出ます！", "%s、馬群を割って抜け出します。"},
		"held_up":          {"%sはすぐには抜け出せません。", "%s、すぐには抜け出せません。"},
		"caught_fader":     {"%sは前の馬の失速に巻き込まれました。", "%s、前の馬の失速に巻き込まれています。"},
	} {
		templates[narrationEventKey{"straight", kind}] = lines
	}
	return templates
}
