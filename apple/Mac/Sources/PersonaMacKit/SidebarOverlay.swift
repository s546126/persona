/// When the window closes what floats over the sidebar (the usage popover). The sidebar is a screen of its own, so its
/// scrim covers the sidebar alone and it hears nothing of a click on the page beside it. The click still does what it
/// does there.
public enum SidebarOverlay {
    public static func closes(open: Bool, clickInSidebar: Bool) -> Bool { open && !clickInSidebar }
}
