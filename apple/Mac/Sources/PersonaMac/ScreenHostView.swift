import AppKit
import PersonaMacKit

/// Holds the open screen. A focused text field takes every key before the screen sees it, so the submit keys are caught
/// here, on their way down as a key equivalent; a screen without `on submitKey()` lets them through.
final class ScreenHostView: NSView {
    var onSubmitKey: (() -> Bool)?

    override func performKeyEquivalent(with event: NSEvent) -> Bool {
        if event.type == .keyDown, !event.isARepeat, SubmitKey.matches(keyCode: event.keyCode, modifiers: Self.modifiers(event)),
           (window?.firstResponder as? NSTextView)?.hasMarkedText() != true, onSubmitKey?() == true {
            return true
        }
        return super.performKeyEquivalent(with: event)
    }

    private static func modifiers(_ event: NSEvent) -> Set<Shortcut.Modifier> {
        var out: Set<Shortcut.Modifier> = []
        if event.modifierFlags.contains(.command) { out.insert(.command) }
        if event.modifierFlags.contains(.control) { out.insert(.control) }
        if event.modifierFlags.contains(.shift) { out.insert(.shift) }
        if event.modifierFlags.contains(.option) { out.insert(.option) }
        return out
    }
}
