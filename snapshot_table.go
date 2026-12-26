package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"serval/design"
	"serval/locales"
)

type tableSort struct {
	column int
	desc   bool
}
type snapshotColumn[T any] struct {
	title   string
	width   float32
	compare func(T, T) int
}

func byValue[T any, V cmp.Ordered](value func(T) V) func(T, T) int {
	return func(a, b T) int { return cmp.Compare(value(a), value(b)) }
}
func byText[T any](value func(T) string) func(T, T) int {
	return byValue(func(row T) string { return strings.ToLower(value(row)) })
}

func cellWidth(width float32) style.Attr {
	if width == 0 {
		return style.Of(style.Grow(1), style.MinWidth(0), style.Basis(0))
	}
	return style.Of(style.Width(width), style.NoShrink(true))
}

// 表头独立于纵向滚动区。筛选结果是本地副本，排序不会修改采集快照。
func snapshotTable[T comparable](key string, order *ui.Signal[tableSort], cols []snapshotColumn[T], actionWidth, rowHeight float32,
	source *ui.Signal[[]T], filter *ui.Signal[string], match func(string, T) bool, loading *ui.Signal[bool], failure *ui.Signal[string], row func(T)) {
	rows := ui.NewMemoFunc(func() []T {
		q := strings.ToLower(strings.TrimSpace(filter.Get()))
		data := source.Get()
		out := make([]T, 0, len(data))
		for _, item := range data {
			if match(q, item) {
				out = append(out, item)
			}
		}
		sort := order.Get()
		if sort.column >= 0 {
			compare := cols[sort.column].compare
			slices.SortStableFunc(out, func(a, b T) int {
				if sort.desc {
					return compare(b, a)
				}
				return compare(a, b)
			})
		}
		return out
	}, nil)
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(3)).Children(func() {
		ui.Row().Style(style.Padding(3, 8), style.Gap(8), style.Align(style.Center), style.Background(design.ColorChip), style.Radius(design.RadiusRow-2), style.NoShrink(true)).Children(func() {
			for i, col := range cols {
				label := func() string {
					s := order.Get()
					if s.column != i {
						return col.title
					}
					if s.desc {
						return col.title + " ↓"
					}
					return col.title + " ↑"
				}
				ui.ButtonBase().Label(label).Tooltip(label).Key(fmt.Sprintf("%sSort:%d", key, i)).
					Style(cellWidth(col.width), style.Height(24), style.Justify(style.Start), style.Align(style.Center), style.Radius(4), design.Hover, hoverBgAttr).
					OnClick(func() {
						s := order.Peek()
						desc := col.title == "CPU" || col.title == locales.TableMemory()
						if s.column == i {
							desc = !s.desc
						}
						order.Set(tableSort{i, desc})
					}).
					Children(func() {
						ui.Text(label).Style(style.FontWeight(600), style.FontSize(design.TextSmall), style.SingleLine(true), style.Ellipsis("…"), style.TextColor(func() style.Color {
							if order.Get().column == i {
								return style.Palette.Accent
							}
							return style.Palette.TextMuted
						}))
					})
			}
			ui.Row().Style(cellWidth(actionWidth), style.Align(style.Center)).Children(func() {
				ui.Text(func() string {
					n, total := len(rows.Get()), len(source.Get())
					if n == total {
						return fmt.Sprint(total)
					}
					return fmt.Sprintf("%d/%d", n, total)
				}).Key(key+"Count").Style(style.FontFeatures("tnum"), style.FontSize(design.TextSmall), style.TextColor(style.Palette.Accent), style.Background(design.ColorAccentSoft), style.Padding(1, 6), style.Radius(design.RadiusChip))
				ui.Spacer()
				ui.Text(locales.PaletteScopeActions()).Style(style.FontWeight(600), style.FontSize(design.TextSmall), style.TextColor(style.Palette.TextMuted))
			})
		})

		ui.Show(func() bool { return !loading.Get() && failure.Get() == "" && len(rows.Get()) == 0 }, func() {
			ui.Text(func() string {
				if len(source.Get()) == 0 {
					return locales.TableEmpty()
				}
				return locales.TableNoMatch()
			}).Style(style.Padding(12, 8), style.TextColor(style.Palette.TextMuted), style.FontSize(design.TextSmall))
		})
		list := ui.List(rows, func(v T) T { return v }, func(v T, _ ui.ListRow) { row(v) }).RowHeight(rowHeight)
		list.Key(key+"Scroll").Style(style.Grow(1), style.MinHeight(90))
		ui.Watch(order.Get, func(_, _ tableSort) { list.ScrollTo(0, style.Start) })
		ui.Watch(filter.Get, func(_, _ string) { list.ScrollTo(0, style.Start) })
	})
}

func snapshotMatches(query string, fields ...string) bool {
	if query == "" {
		return true
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}
