import AppKit

func bitmap(_ data: Data?) -> NSBitmapImageRep {
    guard let data = data, let image = NSBitmapImageRep(data: data) else {
        fatalError("Unable to decode launcher icon")
    }
    return image
}

func png(_ directory: URL, _ name: String) throws -> NSBitmapImageRep {
    bitmap(try Data(contentsOf: directory.appendingPathComponent(name)))
}

// Compare the whole mark including its alpha mask in premultiplied sRGB.
func checkArtwork(_ actual: NSBitmapImageRep, _ reference: NSBitmapImageRep, _ name: String) {
    func pixel(_ image: NSBitmapImageRep, _ x: Int, _ y: Int) -> [CGFloat] {
        let color = image.colorAt(x: (2 * x + 1) * image.pixelsWide / 64,
                                  y: (2 * y + 1) * image.pixelsHigh / 64)!.usingColorSpace(.sRGB)!
        let alpha = color.alphaComponent
        return [color.redComponent * alpha, color.greenComponent * alpha, color.blueComponent * alpha, alpha]
    }
    var error: CGFloat = 0
    for y in 0..<32 {
        for x in 0..<32 {
            error += zip(pixel(actual, x, y), pixel(reference, x, y)).reduce(0) { $0 + abs($1.0 - $1.1) }
        }
    }
    precondition(error / (32 * 32 * 4) < 0.035, "\(name) differs from the brand artwork")
}

let app = CommandLine.arguments[1]
let iconset = URL(fileURLWithPath: CommandLine.arguments[2])
let brand = URL(fileURLWithPath: CommandLine.arguments[3])
let applicationMark = try png(brand, "icon-512.png")
for points in [16, 32, 128, 256, 512] {
    for scale in [1, 2] {
        let name = "icon_\(points)x\(points)\(scale == 2 ? "@2x" : "").png"
        let size = points * scale
        let image = try png(iconset, name)
        precondition(image.pixelsWide == size && image.pixelsHigh == size, "\(name) has incorrect dimensions")
        let reference = size <= 32 ? try png(brand, "icon-\(size).png") : applicationMark
        checkArtwork(image, reference, name)
    }
}
let finder = NSWorkspace.shared.icon(forFile: app)
checkArtwork(bitmap(finder.tiffRepresentation), applicationMark, "Finder icon")
let dock = bitmap(try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[4])))
checkArtwork(dock, applicationMark, "Running Dock tile")
print("Verified packaged icon sizes, Finder icon and running Dock tile")
