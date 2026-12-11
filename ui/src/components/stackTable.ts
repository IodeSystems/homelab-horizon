import type { SxProps, Theme } from "@mui/material/styles";

/**
 * A simple table, stacked on a phone. Put it on the TableContainer's `sx` and
 * give every body cell a `data-label` naming its column.
 *
 * Below `md` the header row is hidden and each row becomes a block; every cell
 * is a line with its column name on the left (from `data-label`) and its value
 * on the right. CSS only: the same cells render at every width, so there is no
 * second layout to drift from the first, and a cell without a label (an empty
 * state spanning the row, an actions cell) simply prints no name.
 *
 * One row per record, or several rows per record with every row but the last
 * marked `data-stack-continues`. A record that expands in place wants a real
 * card instead (see ServiceRow's `layout`).
 */
export const stackOnPhone: SxProps<Theme> = (theme: Theme) => ({
  [theme.breakpoints.down("md")]: {
    "& table, & tbody": { display: "block" },
    "& thead": { display: "none" },
    "& tbody tr": {
      display: "block",
      px: 1.75,
      py: 1.25,
      borderBottom: `1px solid ${theme.palette.divider}`,
    },
    "& tbody tr:last-of-type": { borderBottom: 0 },
    "& tbody td": {
      display: "flex",
      alignItems: "center",
      // Label pushed left by its own margin, EVERYTHING else kept together on
      // the right: space-between spread a two-part value across the row.
      justifyContent: "flex-end",
      // MUI's right-aligned cell sets row-reverse, which would turn flex-end
      // into flex-start; force the reading order.
      flexDirection: "row",
      gap: 1,
      minHeight: 32,
      px: 0,
      py: 0.25,
      border: 0,
      textAlign: "right",
    },
    // A wide value shrinks in place rather than dropping under its label.
    // A value that is itself a flex row (a name and its chip) packs right too.
    "& tbody td > *": { minWidth: 0, justifyContent: "flex-end" },
    "& tbody td[data-label]::before": {
      content: "attr(data-label)",
      flexShrink: 0,
      marginRight: "auto",
      paddingRight: 16,
      textAlign: "left",
      color: theme.palette.text.secondary,
      // The UI font, always: a monospace cell must not make its LABEL mono.
      fontFamily: theme.typography.fontFamily,
      fontSize: "0.72rem",
      fontWeight: 600,
      letterSpacing: "0.04em",
      textTransform: "uppercase",
    },
    // A cell with no label (an actions cell, an empty-state row) is laid out
    // on its own, right-aligned under the labelled lines.
    // A cell spanning the row (a detail row, an empty state) is a plain block.
    "& tbody td[colspan]": { display: "block", textAlign: "left", px: 0 },
    "& tbody td[colspan].MuiTableCell-alignCenter": { textAlign: "center" },
    // A record drawn as several rows: mark every row but its last with
    // data-stack-continues, so the divider falls between records only.
    "& tbody tr[data-stack-continues]": { borderBottom: 0, pb: 0 },
  },
});
