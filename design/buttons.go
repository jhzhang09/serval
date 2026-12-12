package design

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 主次操作共用胶囊轮廓，保留原生按钮的焦点、键盘、禁用和读屏行为。
var (
	buttonFace  = s.Of(s.Radius(20), s.FontWeight(s.Medium), Hover)
	PrimaryFace = s.Of(buttonFace, s.Background(ColorAction), s.TextColor(ColorActionText),
		s.Hover(s.Background(ColorActionHover)), s.Pressed(s.Background(ColorActionPressed)))
)

func Button[V ui.StringValue](label V) ui.Element {
	return ui.Button(label).Style(buttonFace)
}

func PrimaryButton[V ui.StringValue](label V) ui.Element {
	return ui.PrimaryButton(label).Style(PrimaryFace)
}
