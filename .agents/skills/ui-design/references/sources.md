# Sources

The skill paraphrases these sources and adds Factory's own rules. Word budgets are Factory's rules; no source below gives a numeric word limit. Checked 2026-12-18.

| Source | Licence | What the skill takes from it |
|---|---|---|
| [Anthropic skills: frontend-design](https://github.com/anthropics/skills/tree/main/skills/frontend-design) | Apache-2.0 | Structure must carry information; verbs on buttons; errors state the fix; empty states invite one action; line length. Its push for bold, distinctive visuals is overruled here in favour of calm. |
| [Vercel Web Interface Guidelines](https://github.com/vercel-labs/web-interface-guidelines) | MIT | Accessible names for icon-only controls; 24px desktop and 44px touch targets; 16px inputs on phone; `color-scheme` for dark mode; tabular numbers; safe areas; reduced motion. |
| [ui-ux-pro-max skill](https://github.com/nextlevelbuilder/ui-ux-pro-max-skill) | MIT | One SVG icon set and no emoji icons; 4.5:1 text contrast; phone-first widths. |
| [Nielsen Norman Group: Progressive disclosure](https://www.nngroup.com/articles/progressive-disclosure/) | Copyright; paraphrased | Show frequent options first; at most two disclosure levels; one clear path to advanced options. |
| [Linear: How we redesigned the Linear UI](https://linear.app/now/how-we-redesigned-the-linear-ui) | Copyright; paraphrased | Neutral chrome, limited accent colour, reduced visual noise, themes built from a few variables. |
| [WCAG 2.2: Target size (minimum)](https://www.w3.org/WAI/WCAG22/Understanding/target-size-minimum.html) | W3C document licence | 24px minimum target; 44px enhanced target. |
| [Refactoring UI](https://refactoringui.com/) | Copyright book; paraphrased | De-emphasise secondary elements instead of emphasising primary ones; hand-picked spacing scale; no grey text on colour. |
| [GOV.UK: Writing for GOV.UK](https://www.gov.uk/guidance/content-design/writing-for-gov-uk) | Open Government Licence | Plain words; front-load the key words. |
| [Laws of UX](https://lawsofux.com/) | See site | Fewer choices speed decisions (Hick); bigger, closer targets (Fitts); familiar patterns (Jakob). The "7 items" rule is contested, so the skill says "keep lists short" instead. |
| [Material: bottom navigation](https://m1.material.io/components/bottom-navigation.html) | Apache-2.0 | Icon-only only for well-known destinations; otherwise label them. |

## Choices where sources disagree

- **Icon-only or labelled:** after the product owner chose the icons-and-colour style (2026-12-18), icons come first: secondary actions, including Send back in a sticky bar, are icon-only with a tooltip and accessible name; the one primary action, actions that cannot be undone, menus and navigation are words only. Since 2026-12-21 no control shows an icon beside its words.
- **24px or 44px targets:** 44px on phone and for primary controls; 24px minimum on desktop.
- **Bold or calm:** calm. At most one memorable element per screen.
