import type { ReactNode } from "react";
import { Box, Typography } from "@mui/material";

/**
 * The top of a page: its title, what the page is for, and the page's own
 * actions. One component so every page starts the same way. Before it, each
 * page built its own row: h4 on some pages, h5 on others, the subtitle at
 * three spacings, and actions that only some rows let wrap. On a phone the
 * rest pushed the title against the buttons.
 *
 * On a phone the actions drop under the title rather than squeezing it.
 */
export function PageHeader({
  title,
  subtitle,
  actions,
  children,
}: {
  title: ReactNode;
  /** One or two sentences: what this page is, in the operator's terms. */
  subtitle?: ReactNode;
  /** The page's own buttons (Add …, Reload …). */
  actions?: ReactNode;
  /** Anything that belongs to the header but is not a sentence: a status line, chips. */
  children?: ReactNode;
}) {
  return (
    <Box component="header" data-page-header sx={{ mb: 3 }}>
      <Box sx={{ display: "flex", alignItems: "center", justifyContent: "space-between", flexWrap: "wrap", gap: 1.5 }}>
        <Typography
          variant="h5"
          component="h1"
          sx={{ fontWeight: 650, fontSize: { xs: "1.35rem", sm: "1.5rem" }, lineHeight: 1.25, minWidth: 0, overflowWrap: "anywhere" }}
        >
          {title}
        </Typography>
        {actions ? (
          <Box data-page-actions sx={{ display: "flex", flexWrap: "wrap", gap: 1, alignItems: "center" }}>
            {actions}
          </Box>
        ) : null}
      </Box>
      {subtitle ? (
        <Typography variant="body2" color="text.secondary" sx={{ mt: 0.75, maxWidth: "72ch" }}>
          {subtitle}
        </Typography>
      ) : null}
      {children ? <Box sx={{ mt: 1 }}>{children}</Box> : null}
    </Box>
  );
}
