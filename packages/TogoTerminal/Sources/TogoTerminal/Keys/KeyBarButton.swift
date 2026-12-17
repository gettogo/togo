import UIKit

@MainActor enum KeyBarButton {
    /// How far a slim key's face sits inside its 44 point target, top and bottom.
    static let faceInset: CGFloat = 7

    /// `slim` keys are laid out by the row: the face is drawn inside a target the row's height,
    /// with tighter padding. Others, as on the pad, keep a 44 point minimum.
    static func make(title: String, symbol: String?, slim: Bool = false, answer: Bool = false) -> UIButton {
        var configuration = UIButton.Configuration.gray()
        configuration.cornerStyle = .medium
        configuration.contentInsets = slim
            ? NSDirectionalEdgeInsets(top: 4, leading: 9, bottom: 4, trailing: 9)
            : NSDirectionalEdgeInsets(top: 6, leading: 12, bottom: 6, trailing: 12)
        if slim {
            configuration.background.backgroundInsets = NSDirectionalEdgeInsets(
                top: faceInset, leading: 0, bottom: faceInset, trailing: 0
            )
        }
        let textStyle: UIFont.TextStyle = slim ? .subheadline : .callout
        if let symbol {
            configuration.image = UIImage(systemName: symbol)
            configuration.preferredSymbolConfigurationForImage = UIImage.SymbolConfiguration(textStyle: textStyle)
        } else {
            configuration.title = title
            configuration.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { attributes in
                var attributes = attributes
                attributes.font = UIFont.preferredFont(forTextStyle: textStyle)
                return attributes
            }
        }
        let button = answer ? AnswerKeyButton(configuration: configuration) : KeyTargetButton(configuration: configuration)
        button.accessibilityLabel = title
        if !slim {
            button.translatesAutoresizingMaskIntoConstraints = false
            NSLayoutConstraint.activate([
                button.widthAnchor.constraint(greaterThanOrEqualToConstant: 44),
                button.heightAnchor.constraint(greaterThanOrEqualToConstant: 44),
            ])
        }
        return button
    }

    /// What VoiceOver says for a key whose face is an abbreviation.
    static func spokenTitle(_ title: String) -> String {
        switch title {
        case "Esc": "Escape"
        case "Ctrl": "Control"
        case "Alt": "Alt, Option"
        case "^C": "Control C, interrupt"
        case "Back Tab": "Shift Tab"
        case "Ctrl O": "Control O"
        case "/": "Slash"
        case "@": "At Sign"
        case "PgUp": "Page Up"
        case "PgDn": "Page Down"
        default: title
        }
    }

    static func shortcutTitle(_ item: KeyBarItem) -> String {
        let title = item.title.trimmingCharacters(in: .whitespacesAndNewlines)
        if item.action != .compose, !title.isEmpty { return spokenTitle(title) }
        return switch item.action {
        case .ctrlLatch: String(localized: "terminal.keys.accessibility.control", defaultValue: "Control")
        case .altLatch: String(localized: "terminal.keys.accessibility.option", defaultValue: "Option")
        case .shiftLatch: String(localized: "terminal.keys.accessibility.shift", defaultValue: "Shift")
        case .paste: String(localized: "terminal.keys.accessibility.paste", defaultValue: "Paste")
        case .hideKeyboard: String(localized: "terminal.keys.accessibility.hideKeyboard", defaultValue: "Hide Keyboard")
        case .dpad: String(localized: "terminal.keys.accessibility.controller", defaultValue: "Terminal Keys")
        // The legacy compose action now opens the photo picker.
        case .compose: String(localized: "terminal.keys.accessibility.choosePhoto", defaultValue: "Choose Photo")
        case .attach: String(localized: "terminal.keys.accessibility.attachImage", defaultValue: "Attach Image")
        case .dictate: String(localized: "terminal.keys.accessibility.dictate", defaultValue: "Dictate")
        case .steps: String(localized: "terminal.keys.accessibility.runShortcut", defaultValue: "Run Shortcut")
        }
    }

    /// Armed is tinted; locked is filled, so the two read apart without colour alone. With
    /// Differentiate Without Color on, armed also gets an outline, so it reads apart from off by
    /// shape too.
    static func show(
        _ state: ModifierLatch.State, on button: UIButton,
        differentiateWithoutColor: Bool = UIAccessibility.shouldDifferentiateWithoutColor
    ) {
        let title = button.configuration?.title
        var configuration: UIButton.Configuration = switch state {
        case .off: .gray()
        case .once: .tinted()
        case .locked: .filled()
        }
        configuration.cornerStyle = .medium
        configuration.contentInsets = button.configuration?.contentInsets ?? .zero
        configuration.background.backgroundInsets = button.configuration?.background.backgroundInsets ?? .zero
        if state == .once, differentiateWithoutColor {
            configuration.background.strokeColor = .tintColor
            configuration.background.strokeWidth = 2
        }
        configuration.title = title
        configuration.image = button.configuration?.image
        configuration.preferredSymbolConfigurationForImage = button.configuration?.preferredSymbolConfigurationForImage
        configuration.titleTextAttributesTransformer = button.configuration?.titleTextAttributesTransformer
        button.configuration = configuration
        button.isSelected = state != .off
        button.accessibilityValue = switch state {
        case .off: "Off"
        case .once: "On for next key"
        case .locked: "Locked"
        }
    }
}

/// Splits a row of keys into pages of whole keys that each fill the width.
enum KeyRowLayout {
    struct Slot: Equatable {
        var index: Int
        var width: CGFloat
    }

    /// How much wider than its natural width a key on a sparse last page may grow, so one or
    /// two keys left over do not stretch across the whole row.
    static let maximumStretch: CGFloat = 1.6

    static func pages(widths: [CGFloat], available: CGFloat, spacing: CGFloat) -> [[Slot]] {
        guard !widths.isEmpty, available > 0 else { return [] }
        var pages: [[Int]] = [[]]
        var used: CGFloat = 0
        for (index, width) in widths.enumerated() {
            let needed = pages[pages.count - 1].isEmpty ? width : used + spacing + width
            if needed <= available || pages[pages.count - 1].isEmpty {
                pages[pages.count - 1].append(index)
                used = needed
            } else {
                pages.append([index])
                used = width
            }
        }
        return pages.enumerated().map { number, page in
            let natural = page.reduce(0) { $0 + widths[$1] } + spacing * CGFloat(max(0, page.count - 1))
            var extra = max(0, available - natural) / CGFloat(page.count)
            let isLast = number == pages.count - 1
            if isLast, pages.count > 1 {
                let narrowest = page.map { widths[$0] }.min() ?? 0
                extra = min(extra, narrowest * (maximumStretch - 1))
            }
            return page.map { Slot(index: $0, width: widths[$0] + extra) }
        }
    }
}

/// A key can take touches outside its drawn face.
class KeyTargetButton: UIButton {
    var horizontalHitOutset: CGFloat = 0
    var minimumHitWidth: CGFloat = 0

    /// The area that takes a touch, in the button's own coordinates.
    var touchTarget: CGRect {
        bounds.insetBy(dx: -max(horizontalHitOutset, (minimumHitWidth - bounds.width) / 2), dy: 0)
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        touchTarget.contains(point)
    }
}

/// Slim keys keep their widths and spacing. Overlapping hit areas go to the drawn key first,
/// then to the nearest center when the touch falls between keys.
final class KeyTargetsStack: UIStackView {
    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard isUserInteractionEnabled, !isHidden, alpha >= 0.01 else { return nil }
        let buttons = arrangedSubviews.compactMap { $0 as? KeyTargetButton }.filter {
            !$0.isHidden && $0.isEnabled && $0.isUserInteractionEnabled && $0.alpha >= 0.01
                && $0.point(inside: convert(point, to: $0), with: event)
        }
        let key = buttons.first { $0.frame.contains(point) } ?? buttons.min {
            abs($0.center.x - point.x) < abs($1.center.x - point.x)
        }
        if let key { return key }
        return super.hitTest(point, with: event)
    }
}
