import Darwin
import SwiftUI
import Testing
import UIKit

/// A hosted view and its own accessibility tree, independent of other tests' windows.
@MainActor final class LayoutTestHost {
    struct Element {
        let label: String
        let id: String?
        let frame: CGRect
    }

    let window: UIWindow
    let controller: UIHostingController<AnyView>
    private let previous: UIWindow?
    var view: UIView { controller.view }

    init(_ content: some View, width: CGFloat, height: CGFloat) throws {
        let foreground = try Self.foregroundWindow()
        let scene = try #require(foreground.windowScene)
        previous = scene.keyWindow
        controller = UIHostingController(rootView: AnyView(content))
        controller.safeAreaRegions = []
        window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: width, height: height)
        window.rootViewController = controller
        window.makeKeyAndVisible()
        settle()
    }

    static func foregroundWindow() throws -> UIWindow {
        let windows = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
            .filter { $0.activationState == .foregroundActive }.flatMap(\.windows).filter { !$0.isHidden }
        return try #require(windows.first(where: \.isKeyWindow) ?? windows.first,
                            "The hosted app has no visible window in a foreground-active scene. Run the Togo Test action with -ui-fakes and check the simulator for a blocking prompt.")
    }

    func settle() {
        for _ in 0..<4 {
            window.layoutIfNeeded()
            controller.view.layoutIfNeeded()
            RunLoop.main.run(until: .now + 0.025)
        }
    }

    func close() {
        window.isHidden = true
        window.rootViewController = nil
        previous?.makeKeyAndVisible()
    }

    func native<T: UIView>(_ type: T.Type, matching: (T) -> Bool = { _ in true }) -> T? {
        func find(_ view: UIView) -> T? {
            if let found = view as? T, matching(found) { return found }
            for child in view.subviews {
                if let found = find(child) { return found }
            }
            return nil
        }
        return find(view)
    }

    func elements() throws -> [Element] {
        try #require(!window.isHidden && window.windowScene?.activationState == .foregroundActive,
                     "The layout test window needs a foreground-active scene to read its accessibility hierarchy.")
        #if targetEnvironment(simulator)
        let elements = readSimulatorElements()
        #else
        let elements = readElements()
        #endif
        try #require(!elements.isEmpty, "The foreground layout test window returned no labeled accessibility elements. Check that the simulator accessibility runtime is available.")
        return elements
    }

    private func readElements() -> [Element] {
        var seen: Set<ObjectIdentifier> = []
        func visit(_ object: NSObject) -> [Element] {
            guard seen.insert(ObjectIdentifier(object)).inserted else { return [] }
            var result: [Element] = []
            if object.isAccessibilityElement, let label = object.accessibilityLabel {
                result.append(.init(label: label,
                    id: (object as? UIAccessibilityIdentification)?.accessibilityIdentifier,
                    frame: object.accessibilityFrame))
            }
            for child in object.accessibilityElements ?? [] {
                if let child = child as? NSObject { result += visit(child) }
            }
            let count = object.accessibilityElementCount()
            if count > 0, count < 1000 {
                for index in 0..<count {
                    if let child = object.accessibilityElement(at: index) as? NSObject { result += visit(child) }
                }
            }
            if let view = object as? UIView { for child in view.subviews { result += visit(child) } }
            return result
        }
        return visit(view)
    }

    #if targetEnvironment(simulator)
    private func readSimulatorElements() -> [Element] {
        // Hosted unit tests have no UI automation session to initialize SwiftUI accessibility.
        // Use the simulator runtime only for this read, then restore its previous setting.
        let root = ProcessInfo.processInfo.environment["IPHONE_SIMULATOR_ROOT"] ?? ""
        guard let library = dlopen(root + "/usr/lib/libAccessibility.dylib", RTLD_LAZY) else {
            return readElements()
        }
        defer { dlclose(library) }
        guard let read = dlsym(library, "_AXSAutomationEnabled"),
              let write = dlsym(library, "_AXSSetAutomationEnabled") else {
            return readElements()
        }
        let getEnabled = unsafeBitCast(read, to: (@convention(c) () -> Int32).self)
        let setEnabled = unsafeBitCast(write, to: (@convention(c) (Int32) -> Void).self)
        let previous = getEnabled()
        guard previous == 0 else { return readElements() }
        setEnabled(1)
        defer { setEnabled(previous) }
        settle()
        return readElements()
    }
    #endif
}
