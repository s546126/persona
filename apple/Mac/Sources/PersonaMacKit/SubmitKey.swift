/// Control or Command with Return: the web's "send this form" keys. A focused text field keeps plain Return, and Shift or
/// Option with Return is its line break, so only these two reach the screen (its `on submitKey()`).
public enum SubmitKey {
    private static let returnKeyCodes: Set<UInt16> = [36, 76]

    public static func matches(keyCode: UInt16, modifiers: Set<Shortcut.Modifier>) -> Bool {
        returnKeyCodes.contains(keyCode) && (modifiers == [.command] || modifiers == [.control])
    }
}
