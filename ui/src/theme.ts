import { alpha, createTheme } from "@mui/material/styles";
import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";

/**
 * THE ONE PLACE A COLOUR IS CHOSEN.
 *
 * Quiet and neutral on purpose: an ops console is stared at, so the surfaces
 * are near-black greys with hairline borders, there is ONE accent (indigo),
 * and red/amber/green mean status and nothing else. A component that needs a
 * raw colour (a sparkline stroke, a status dot) imports `status` or `surface`
 * from here instead of writing a hex literal — thirty hand-picked oranges was
 * how the old palette drifted.
 *
 * Fonts are self-hosted (@fontsource), never fetched: hz runs on boxes that may
 * have no route to a font CDN.
 */

export const surface = {
  /** The page behind everything. */
  base: "#0c0e11",
  /** Cards, sidebar, tables: the default Paper. */
  paper: "#121519",
  /** Menus, dialogs, tooltips: anything floating above a paper. */
  raised: "#181c21",
  /** Code blocks, logs, config dumps: recessed below the paper. */
  code: "#090b0d",
  /** Hairline between regions. */
  border: "rgba(255,255,255,0.08)",
  borderStrong: "rgba(255,255,255,0.14)",
  /** A row or region that is slightly set apart, not highlighted. */
  subtle: "rgba(255,255,255,0.025)",
  hover: "rgba(255,255,255,0.04)",
} as const;

export const status = {
  ok: "#34d399",
  warn: "#fbbf24",
  bad: "#f87171",
  info: "#60a5fa",
  muted: "#5c6570",
  /** Never sampled yet — present but empty, distinct from muted/disabled. */
  unknown: "#363c44",
} as const;

/** Categorical series colours for charts: distinct from the status colours. */
export const series = ["#818cf8", "#22d3ee", "#f472b6", "#a3e635", "#fb923c"] as const;

export const accent = "#818cf8";

export const fonts = {
  sans: '"Inter Variable", Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif',
  mono: '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
} as const;

declare module "@mui/material/styles" {
  interface TypographyVariants {
    /**
     * Not a variant — a font stack. MUI's `sx` resolves `fontFamily` through
     * `theme.typography`, so every `sx={{ fontFamily: "monospace" }}` in the
     * app lands on this stack without being edited.
     */
    monospace: string;
  }
  interface TypographyVariantsOptions {
    monospace?: string;
  }
}

const SEVERITIES = ["success", "info", "warning", "error"] as const;
const CHIP_COLORS = ["primary", "secondary", "success", "info", "warning", "error"] as const;

const theme = createTheme({
  palette: {
    mode: "dark",
    background: { default: surface.base, paper: surface.paper },
    primary: { main: accent, light: "#a5b4fc", dark: "#6366f1" },
    secondary: { main: "#94a3b8" },
    success: { main: status.ok },
    warning: { main: status.warn },
    error: { main: status.bad },
    info: { main: status.info },
    text: { primary: "#e6e8eb", secondary: "#9aa3ae", disabled: "#5c6570" },
    divider: surface.border,
    action: { hover: surface.hover, selected: alpha(accent, 0.12) },
  },
  shape: { borderRadius: 8 },
  typography: {
    fontFamily: fonts.sans,
    monospace: fonts.mono,
    fontSize: 14,
    h4: { fontSize: "1.625rem", fontWeight: 650, letterSpacing: "-0.02em" },
    h5: { fontSize: "1.3rem", fontWeight: 650, letterSpacing: "-0.015em" },
    h6: { fontSize: "1.0625rem", fontWeight: 620, letterSpacing: "-0.01em" },
    subtitle1: { fontSize: "0.95rem", fontWeight: 600 },
    subtitle2: { fontSize: "0.85rem", fontWeight: 600 },
    body1: { fontSize: "0.9375rem", lineHeight: 1.55 },
    body2: { fontSize: "0.875rem", lineHeight: 1.55 },
    caption: { fontSize: "0.75rem", lineHeight: 1.5 },
    overline: { fontSize: "0.6875rem", fontWeight: 600, letterSpacing: "0.08em" },
    button: { textTransform: "none", fontWeight: 550 },
  },
  components: {
    MuiCssBaseline: {
      styleOverrides: {
        body: {
          backgroundColor: surface.base,
          fontFeatureSettings: '"cv11", "ss01"',
          WebkitFontSmoothing: "antialiased",
          MozOsxFontSmoothing: "grayscale",
        },
        "code, kbd, pre, samp": { fontFamily: fonts.mono, fontSize: "0.92em" },
        // A bare router <Link> rendered the browser's default blue. Anything
        // with its own colour (Button, MenuItem, a Link with style/sx) is a
        // class and wins over this element rule.
        a: {
          color: "#a5b4fc",
          textDecorationColor: alpha("#a5b4fc", 0.4),
          textUnderlineOffset: "2px",
        },
        "a:hover": { textDecorationColor: "#a5b4fc" },
        "::selection": { backgroundColor: alpha(accent, 0.35) },
        // Thin, dark scrollbars: the default light-grey gutter is the single
        // loudest thing on a dark page under Linux and Windows.
        "*": { scrollbarWidth: "thin", scrollbarColor: `${surface.borderStrong} transparent` },
      },
    },

    // ---- surfaces: flat, bordered, no MUI dark-mode overlay ----------------
    MuiPaper: {
      defaultProps: { elevation: 0 },
      styleOverrides: {
        root: { backgroundImage: "none" },
        elevation0: { border: `1px solid ${surface.border}` },
        outlined: { borderColor: surface.border },
      },
    },
    MuiCard: { defaultProps: { elevation: 0 } },
    MuiAccordion: {
      defaultProps: { elevation: 0, disableGutters: true },
      styleOverrides: { root: { border: `1px solid ${surface.border}`, "&::before": { display: "none" } } },
    },
    MuiMenu: {
      styleOverrides: {
        paper: {
          backgroundColor: surface.raised,
          border: `1px solid ${surface.borderStrong}`,
          boxShadow: "0 12px 32px rgba(0,0,0,0.5)",
        },
      },
    },
    MuiPopover: {
      styleOverrides: {
        paper: { backgroundColor: surface.raised, border: `1px solid ${surface.borderStrong}` },
      },
    },
    MuiDialog: {
      styleOverrides: {
        paper: {
          backgroundColor: surface.raised,
          border: `1px solid ${surface.borderStrong}`,
          borderRadius: 12,
          boxShadow: "0 24px 64px rgba(0,0,0,0.6)",
        },
      },
    },
    MuiCardContent: {
      styleOverrides: {
        root: ({ theme }) => ({ [theme.breakpoints.down("sm")]: { padding: 14, "&:last-child": { paddingBottom: 16 } } }),
      },
    },
    MuiDialogTitle: { styleOverrides: { root: { fontSize: "1.0625rem", fontWeight: 620 } } },
    MuiDrawer: {
      styleOverrides: { paper: { backgroundColor: surface.paper, borderColor: surface.border } },
    },
    MuiDivider: { styleOverrides: { root: { borderColor: surface.border } } },

    // ---- alerts: tinted, thin border, never a filled slab ------------------
    // Most of the app's ~260 Alerts are explanations, not alarms. INFO is
    // therefore neutral grey; colour is kept for success/warning/error so a
    // coloured box still means something.
    MuiAlert: {
      styleOverrides: {
        root: ({ theme }) => ({
          borderRadius: 8,
          padding: "6px 14px",
          fontSize: "0.875rem",
          alignItems: "flex-start",
          color: theme.palette.text.primary,
          "& .MuiAlert-icon": { opacity: 1, padding: "8px 0", marginRight: 10, fontSize: 20 },
          "& .MuiAlert-message": { padding: "8px 0" },
          "& .MuiAlert-action": { paddingTop: 2 },
          variants: [
            ...SEVERITIES.filter((s) => s !== "info").map((s) => ({
              props: { variant: "standard" as const, severity: s },
              style: {
                backgroundColor: alpha(theme.palette[s].main, 0.07),
                border: `1px solid ${alpha(theme.palette[s].main, 0.25)}`,
                "& .MuiAlert-icon": { color: theme.palette[s].main },
              },
            })),
            {
              props: { variant: "standard" as const, severity: "info" as const },
              style: {
                backgroundColor: surface.subtle,
                border: `1px solid ${surface.border}`,
                color: theme.palette.text.secondary,
                "& .MuiAlert-icon": { color: theme.palette.text.secondary },
              },
            },
            ...SEVERITIES.map((s) => ({
              props: { variant: "outlined" as const, severity: s },
              style: {
                borderColor: alpha(theme.palette[s].main, 0.35),
                "& .MuiAlert-icon": { color: theme.palette[s].main },
              },
            })),
          ],
        }),
      },
    },
    MuiAlertTitle: { styleOverrides: { root: { fontWeight: 600, fontSize: "0.875rem", marginBottom: 2 } } },

    // ---- chips: small, soft-tinted ------------------------------------------
    MuiChip: {
      styleOverrides: {
        root: ({ theme }) => ({
          borderRadius: 6,
          fontWeight: 500,
          variants: [
            {
              props: { variant: "filled" as const, color: "default" as const },
              style: { backgroundColor: "rgba(255,255,255,0.07)" },
            },
            ...CHIP_COLORS.map((c) => ({
              props: { variant: "filled" as const, color: c },
              style: {
                backgroundColor: alpha(theme.palette[c].main, 0.16),
                color: theme.palette[c].light,
                "& .MuiChip-icon, & .MuiChip-deleteIcon": { color: theme.palette[c].main },
              },
            })),
            {
              props: { variant: "outlined" as const, color: "default" as const },
              style: { borderColor: surface.borderStrong, color: theme.palette.text.secondary },
            },
            ...CHIP_COLORS.map((c) => ({
              props: { variant: "outlined" as const, color: c },
              style: { borderColor: alpha(theme.palette[c].main, 0.45) },
            })),
          ],
        }),
        sizeSmall: { height: 22, fontSize: "0.75rem", "& .MuiChip-label": { paddingLeft: 7, paddingRight: 7 } },
      },
    },

    // ---- controls -----------------------------------------------------------
    MuiButton: {
      defaultProps: { disableElevation: true },
      styleOverrides: {
        // A label never wraps: "Port / Map" on two lines is a broken button.
        // A row that runs out of room wraps its BUTTONS instead.
        root: { borderRadius: 6, whiteSpace: "nowrap" },
        outlined: { borderColor: surface.borderStrong },
      },
    },
    MuiButtonBase: { defaultProps: { disableRipple: true } },
    MuiIconButton: { styleOverrides: { root: { borderRadius: 6 } } },
    MuiOutlinedInput: {
      styleOverrides: {
        root: {
          "& .MuiOutlinedInput-notchedOutline": { borderColor: surface.borderStrong },
          "&:hover .MuiOutlinedInput-notchedOutline": { borderColor: "rgba(255,255,255,0.24)" },
        },
      },
    },
    MuiTooltip: {
      styleOverrides: {
        tooltip: {
          backgroundColor: "#22262d",
          border: `1px solid ${surface.borderStrong}`,
          fontSize: "0.75rem",
          fontWeight: 450,
          padding: "6px 10px",
        },
        arrow: { color: "#22262d" },
      },
    },
    MuiTabs: {
      // Scrollable by default, with arrows on touch screens too. The standard
      // variant CLIPS: on a phone the Services filter tabs past "Internal" were
      // not just hidden but unreachable, and Settings' arrows were suppressed
      // on mobile, leaving a cut-off word as the only hint there was more.
      defaultProps: { variant: "scrollable", scrollButtons: "auto", allowScrollButtonsMobile: true },
      styleOverrides: {
        indicator: { height: 2, borderRadius: 2 },
        scrollButtons: { width: 32, "&.Mui-disabled": { opacity: 0.25 } },
      },
    },
    MuiTab: {
      styleOverrides: { root: { textTransform: "none", fontWeight: 550, minHeight: 40 } },
    },
    MuiLinearProgress: { styleOverrides: { root: { borderRadius: 2 } } },
    MuiBadge: { styleOverrides: { badge: { fontWeight: 600 } } },

    // ---- tables: dense, quiet headers, hairline rows -----------------------
    MuiTableCell: {
      styleOverrides: {
        root: { borderBottom: `1px solid ${surface.border}` },
        head: ({ theme }) => ({
          color: theme.palette.text.secondary,
          fontSize: "0.72rem",
          fontWeight: 600,
          letterSpacing: "0.04em",
          textTransform: "uppercase",
          whiteSpace: "nowrap",
        }),
      },
    },
    MuiTableRow: {
      styleOverrides: {
        root: {
          "&.MuiTableRow-hover:hover": { backgroundColor: surface.hover },
          "&:last-child > td": { borderBottom: 0 },
        },
      },
    },
    MuiListItemButton: {
      styleOverrides: {
        root: {
          borderRadius: 6,
          "&.Mui-selected": { backgroundColor: alpha(accent, 0.12) },
          "&.Mui-selected:hover": { backgroundColor: alpha(accent, 0.18) },
        },
      },
    },
  },
});

export default theme;
