// Package design 定义 Serval 的视觉规范：配色、字体、图标和主机斑纹。
//
// 浅色用天蓝与淡紫衬托白色工作区，深色用夜蓝衬托石墨色工作区。
// 主操作使用高对比的中性色，靛蓝标示焦点和选中状态。红色只留给生产环境和危险操作。
package design

import (
	"embed"
	"io/fs"
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 字号。用系统字体（SF Pro、苹方等），中英文的字形和字重都更统一。
const (
	TextSmall   float32 = 11.5
	TextBody    float32 = 13
	TextHeading float32 = 15
	TextDisplay float32 = 26
)

// 圆角和间距。层级越高圆角越大：卡片 > 行和按钮 > 小标签。
const (
	RadiusCard float32 = 14
	RadiusRow  float32 = 10
	RadiusChip float32 = 8
	// Gap 是卡片之间、卡片和窗口边缘之间的空隙。
	Gap float32 = 8
	// ScrollGutter 为覆盖式滚动条的完整拖动区和正文间隙保留位置。
	ScrollGutter float32 = 16
)

// Colors 是 ui.Theme 之外的界面颜色。
type Colors struct {
	Dark bool
	// Wash 是窗口的底色渐变，Glow 是叠在上面、从右上角散开的光。
	Wash, Glow ui.LinearGradient
	// Card 是终端、文件抽屉这类内容卡片的底，CardBorder 和 CardShadow 让它浮起来。
	Card, CardBorder, CardShadow s.Color
	// Hairline 是卡片内部的分隔线。
	Hairline s.Color
	// Hover 是列表行悬停时的底；Selected 和 SelectedShadow 是选中行“浮起”的样子。
	Hover, Selected, SelectedShadow s.Color
	// TextFaint 用于计数、快捷键提示这类最次要的文字。
	TextFaint s.Color
	// Chip 是小标签的底。
	Chip s.Color
	// Danger 标记生产环境和危险操作，DangerSoft 是它的浅底。
	Danger, DangerSoft s.Color
	// Live 表示连接正常。
	Live s.Color
	// Veil 盖在未激活的窗格上。
	Veil s.Color
	// Scrim 是弹窗背后压暗整个窗口的一层，玻璃面板透出的就是它和下面的界面。
	Scrim s.Color
}

func wash(top, bottom string) ui.LinearGradient {
	return ui.LinearGradient{Angle: 180, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.Hex(top), At: 0}, {Color: s.Hex(bottom), At: 1},
	}}
}

func glow(c s.Color) ui.LinearGradient {
	return ui.LinearGradient{Angle: 225, Oklab: true, Stops: []ui.GradientStop{
		{Color: c, At: 0}, {Color: c.Alpha(0), At: 0.55},
	}}
}

var (
	darkColors  = buildColors(true)
	lightColors = buildColors(false)
	darkTheme   = buildTheme(true, darkColors)
	lightTheme  = buildTheme(false, lightColors)
)

// 自适应颜色令牌与可复用样式包：绘制时随当前窗口主题自动解析，无需在视图中层层传递 Colors。
var (
	ColorCard           = s.LightDark(lightColors.Card, darkColors.Card)
	ColorCardBorder     = s.LightDark(lightColors.CardBorder, darkColors.CardBorder)
	ColorCardShadow     = s.LightDark(lightColors.CardShadow, darkColors.CardShadow)
	ColorHairline       = s.LightDark(lightColors.Hairline, darkColors.Hairline)
	ColorHover          = s.LightDark(lightColors.Hover, darkColors.Hover)
	ColorSelected       = s.LightDark(lightColors.Selected, darkColors.Selected)
	ColorSelectedShadow = s.LightDark(lightColors.SelectedShadow, darkColors.SelectedShadow)
	ColorTextFaint      = s.LightDark(lightColors.TextFaint, darkColors.TextFaint)
	ColorChip           = s.LightDark(lightColors.Chip, darkColors.Chip)
	ColorDanger         = s.LightDark(lightColors.Danger, darkColors.Danger)
	ColorDangerSoft     = s.LightDark(lightColors.DangerSoft, darkColors.DangerSoft)
	ColorLive           = s.LightDark(lightColors.Live, darkColors.Live)
	ColorVeil           = s.LightDark(lightColors.Veil, darkColors.Veil)
	ColorScrim          = s.LightDark(lightColors.Scrim, darkColors.Scrim)
	ColorAccentSoft     = s.Palette.Accent.Alpha(0.12)
	// 主操作和表单分开配色，避免同步改变选框、焦点和终端光标。
	ColorAction        = s.Palette.Text
	ColorActionText    = ColorCard
	ColorActionHover   = s.LightDark(s.Hex("#292D36"), s.Hex("#DEE6F4"))
	ColorActionPressed = s.LightDark(s.Hex("#383E4C"), s.Hex("#C4CFE3"))
	ColorRailControl   = s.LightDark(s.RGBA(255, 255, 255, 0.58), s.RGBA(255, 255, 255, 0.11))
	ColorRailEdge      = s.LightDark(s.RGBA(255, 255, 255, 0.62), s.RGBA(190, 218, 255, 0.16))

	// 低饱和渐变只用于窗口和面板，终端及可编辑区域使用纯色。
	SidebarWash = ui.LinearGradient{Angle: 168, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(s.Hex("#B3D2FF"), s.Hex("#253858")), At: 0},
		{Color: s.LightDark(s.Hex("#D4D9FC"), s.Hex("#2B304C")), At: 0.52},
		{Color: s.LightDark(s.Hex("#BFDDFE"), s.Hex("#203449")), At: 1},
	}}
	SheetWash = ui.LinearGradient{Angle: 155, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(s.Hex("#F3F7FF"), s.Hex("#222B3E")), At: 0},
		{Color: s.LightDark(s.Hex("#FBFAFE"), s.Hex("#1C2130")), At: 0.48},
		{Color: s.LightDark(s.Hex("#F4F6FB"), s.Hex("#191D27")), At: 1},
	}}
	HomeWash = ui.LinearGradient{Angle: 155, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(s.Hex("#F2F7FF"), s.Hex("#182235")), At: 0},
		{Color: ColorCard, At: 0.48},
		{Color: s.LightDark(s.Hex("#F5F3FF"), s.Hex("#1C1F30")), At: 1},
	}}

	Wash = ui.LinearGradient{Angle: 180, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(lightColors.Wash.Stops[0].Color, darkColors.Wash.Stops[0].Color), At: 0},
		{Color: s.LightDark(lightColors.Wash.Stops[1].Color, darkColors.Wash.Stops[1].Color), At: 1},
	}}
	WashTranslucent = ui.LinearGradient{Angle: 180, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(lightColors.Wash.Stops[0].Color.Alpha(0.9), darkColors.Wash.Stops[0].Color.Alpha(0.9)), At: 0},
		{Color: s.LightDark(lightColors.Wash.Stops[1].Color.Alpha(0.9), darkColors.Wash.Stops[1].Color.Alpha(0.9)), At: 1},
	}}
	Glow = ui.LinearGradient{Angle: 225, Oklab: true, Stops: []ui.GradientStop{
		{Color: s.LightDark(lightColors.Glow.Stops[0].Color, darkColors.Glow.Stops[0].Color), At: 0},
		{Color: s.LightDark(lightColors.Glow.Stops[1].Color, darkColors.Glow.Stops[1].Color), At: 0.55},
	}}

	// PanelHeader 用同一层淡色区分终端和抽屉的工具栏，正文保持纯色。
	PanelHeader = ui.GradientFill(ui.LinearGradient{
		Angle: 95, Oklab: true,
		From: s.LightDark(s.Hex("#F4F8FF"), s.Hex("#202A3C")),
		To:   s.LightDark(s.Hex("#FBF9FE"), s.Hex("#202332")),
	})
	// CardStyle 让元素像卡片一样浮起：细边加两层阴影，一层贴近、一层散开。
	CardStyle = Raised(RadiusCard)
	// ConfigGroup 用统一的底色和细边区分一组关联字段。
	ConfigGroup = s.Of(
		s.Padding(12, 14), s.Gap(10), s.Radius(RadiusCard),
		s.Background(ColorCard), s.BorderWidth(1), s.BorderColor(ColorHairline),
	)
	// RowCardStyle 用于中等圆角面板或卡片容器。
	RowCardStyle = s.Of(s.Radius(RadiusRow), s.Background(ColorHover), s.BorderWidth(1), s.BorderColor(ColorHairline))
	// IconButtonStyle 用于工具栏 28x28 图标按钮。
	IconButtonStyle = s.Of(
		s.Size(28),
		s.Align(s.Center), s.Justify(s.Center),
		s.Radius(RadiusRow), s.NoShrink(true),
		s.Hover(s.Background(ColorHover)),
	)
	TextMutedStyle   = s.TextColor(s.Palette.TextMuted)
	TextFaintStyle   = s.TextColor(ColorTextFaint)
	TextSmallStyle   = s.FontSize(TextSmall)
	TextHeadingStyle = s.Of(s.FontSize(TextHeading), s.FontWeight(s.Semibold))
)

// Raised 返回带细边和两层柔和阴影的浮起卡片样式属性包。
func Raised(radius float32) s.Attr {
	return s.Of(
		s.Radius(radius),
		s.Background(ColorCard),
		s.BorderWidth(1),
		s.BorderColor(ColorCardBorder),
		s.Shadow(
			s.BoxShadow{Y: 1, Blur: 2, Color: ColorCardShadow},
			s.BoxShadow{Y: 8, Blur: 24, Spread: -8, Color: ColorCardShadow},
		),
	)
}

// Of 返回指定外观的界面颜色（只读预计算值，零每帧分配）。
func Of(dark bool) Colors {
	if dark {
		return darkColors
	}
	return lightColors
}

func buildColors(dark bool) Colors {
	if dark {
		return Colors{
			Dark:           true,
			Wash:           wash("#101727", "#17243A"),
			Glow:           glow(s.RGBA(126, 135, 220, 0.22)),
			Card:           s.Hex("#171B24"),
			CardBorder:     s.RGBA(255, 255, 255, 0.07),
			CardShadow:     s.RGBA(0, 0, 0, 0.45),
			Hairline:       s.RGBA(255, 255, 255, 0.07),
			Hover:          s.RGBA(255, 255, 255, 0.05),
			Selected:       s.RGBA(255, 255, 255, 0.12),
			SelectedShadow: s.RGBA(0, 0, 0, 0.3),
			TextFaint:      s.Hex("#929CB0"),
			Chip:           s.RGBA(255, 255, 255, 0.07),
			Danger:         s.Hex("#FF6B6F"),
			DangerSoft:     s.RGBA(255, 107, 111, 0.14),
			Live:           s.Hex("#3DD68C"),
			Veil:           s.RGBA(14, 16, 24, 0.45),
			Scrim:          s.RGBA(4, 9, 19, 0.36),
		}
	}
	return Colors{
		Wash:           wash("#9ABBF4", "#CADFFC"),
		Glow:           glow(s.RGBA(238, 209, 255, 0.54)),
		Card:           s.Hex("#FFFFFF"),
		CardBorder:     s.RGBA(16, 20, 40, 0.07),
		CardShadow:     s.RGBA(28, 46, 87, 0.10),
		Hairline:       s.RGBA(16, 20, 40, 0.07),
		Hover:          s.RGBA(31, 57, 101, 0.055),
		Selected:       s.RGBA(255, 255, 255, 0.86),
		SelectedShadow: s.RGBA(40, 63, 103, 0.13),
		TextFaint:      s.Hex("#596782"),
		Chip:           s.RGBA(35, 53, 89, 0.055),
		Danger:         s.Hex("#C22A30"),
		DangerSoft:     s.RGBA(217, 58, 63, 0.09),
		Live:           s.Hex("#1F9D5C"),
		Veil:           s.RGBA(255, 255, 255, 0.42),
		Scrim:          s.RGBA(28, 41, 66, 0.13),
	}
}

// Theme 返回 MyGo 控件使用的主题副本。
func Theme(dark bool) *ui.Theme {
	var copyTheme ui.Theme
	if dark {
		copyTheme = darkTheme
	} else {
		copyTheme = lightTheme
	}
	return &copyTheme
}

func buildTheme(dark bool, colors Colors) ui.Theme {
	var t *ui.Theme
	if dark {
		t = ui.DarkTheme()
		t.Background = s.Hex("#151924")
		t.Surface = s.Hex("#282E3A")
		t.SurfaceHover = s.Hex("#333C4B")
		t.SurfacePressed = s.Hex("#3E4859")
		t.Border = s.RGBA(255, 255, 255, 0.055)
		t.Text = s.Hex("#F3F6FC")
		t.TextMuted = s.Hex("#B5C0D4")
		t.Accent = s.Hex("#A7B8FF")
		t.AccentHover = s.Hex("#C1CDFF")
		t.AccentPressed = s.Hex("#95A7FA")
		t.AccentText = s.Hex("#101727")
		t.Selection = s.Hex("#2E3A7A")
		t.Warning = s.Hex("#63CEF0")
		t.Scrollbar = s.RGBA(255, 255, 255, 0.2)
		t.MenuHighlight = s.Hex("#253152")
		t.MenuHighlightText = s.Hex("#F3F6FC")
	} else {
		t = ui.LightTheme()
		t.Background = s.Hex("#F8FAFD")
		t.Surface = s.Hex("#F0F2F5")
		t.SurfaceHover = s.Hex("#E5E9F0")
		t.SurfacePressed = s.Hex("#DCE2EC")
		t.Border = s.RGBA(32, 47, 75, 0.035)
		t.Text = s.Hex("#101318")
		t.TextMuted = s.Hex("#36435C")
		t.Accent = s.Hex("#344CAD")
		t.AccentHover = s.Hex("#2B3F96")
		t.AccentPressed = s.Hex("#223378")
		t.AccentText = s.Hex("#FFFFFF")
		t.Selection = s.Hex("#CADCFF")
		t.Warning = s.Hex("#0B627E")
		t.Scrollbar = s.RGBA(16, 20, 40, 0.22)
		t.MenuHighlight = s.Hex("#E7EDFB")
		t.MenuHighlightText = s.Hex("#182552")
	}
	t.Danger = colors.Danger
	t.Success = colors.Live
	t.Focus = t.Accent
	t.BorderStrong = t.TextMuted.Alpha(0.52)
	t.InactiveAccent = t.Accent
	t.Radius = RadiusChip
	t.FontSize = TextBody
	return *t
}

// Terminal 返回终端配色。终端的底就是卡片的底，所以终端和卡片是一个整体。
// 16 色都按卡片底色校验过对比度（见 tokens_test.go）。
func Terminal(dark bool) *terminal.Theme {
	colors := Of(dark)
	t := Theme(dark)
	theme := &terminal.Theme{
		Foreground: t.Text,
		Background: colors.Card,
		Cursor:     t.Accent,
		CursorText: colors.Card,
		Selection:  t.Selection,
	}
	if dark {
		theme.Palette = hexes(
			"#3A3F4E", "#FF7A7E", "#4FD69A", "#F5C35B", "#7C9BFF", "#C792FF", "#4CD3E8", "#C9CDD8",
			"#6B7182", "#FF9A9D", "#74E4B0", "#FFD47E", "#9DB4FF", "#D8AEFF", "#7FE2F0", "#F4F5F8",
		)
	} else {
		theme.Palette = hexes(
			"#1B1D24", "#D12F35", "#14834B", "#9A6200", "#2F55D4", "#8E3CCB", "#0A7C93", "#5F6373",
			"#454956", "#B8252B", "#0F6E3F", "#7E5000", "#2545B3", "#7631AB", "#086679", "#3F4250",
		)
	}
	return theme
}

func hexes(values ...string) (palette [16]s.Color) {
	for i, v := range values {
		palette[i] = s.Hex(v)
	}
	return palette
}

// FontTerminal 优先使用用户已安装的 Nerd Font，提示符图标才能正常显示，
// 最后回退到应用自带的 JetBrains Mono。
const FontTerminal = "JetBrainsMono Nerd Font Mono, JetBrainsMono Nerd Font, Hack Nerd Font Mono, MesloLGS NF, JetBrains Mono"

//go:embed fonts/JetBrainsMono.ttf
var jetBrainsMono []byte

var fontsOnce sync.Once

// RegisterFonts 注册应用自带的字体，可重复调用。
func RegisterFonts() {
	fontsOnce.Do(func() {
		ui.RegisterFont(jetBrainsMono, "JetBrains Mono")
	})
}

// TerminalFontWith 根据指定的字体族、字号和行高生成终端字体配置。
// 未指定（零值）的参数使用规范默认值。
func TerminalFontWith(family string, size, lineHeight float32) terminal.Font {
	if family == "" {
		family = FontTerminal
	}
	if size <= 0 {
		size = 13
	}
	if lineHeight <= 0 {
		lineHeight = 1.15
	}
	return terminal.Font{Family: family, Size: size, LineHeight: lineHeight}
}

// TerminalFont 返回终端字体设置。
func TerminalFont() terminal.Font {
	return TerminalFontWith("", 13, 1.15)
}

//go:embed icons/*.svg
var iconFiles embed.FS

var icons = func() map[string]*ui.SVG {
	m := make(map[string]*ui.SVG)
	entries, err := fs.ReadDir(iconFiles, "icons")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".svg") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".svg")
		data, err := iconFiles.ReadFile("icons/" + e.Name())
		if err != nil {
			panic(err)
		}
		m[name] = ui.MustParseSVG(data)
	}
	return m
}()

// Icon 按名称返回预加载的 Lucide 图标（只读无锁）。名称写错属于编程错误，会直接 panic。
func Icon(name string) *ui.SVG {
	svg, ok := icons[name]
	if !ok {
		panic("unknown icon: " + name)
	}
	return svg
}
