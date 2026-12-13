import AppKit
import CoreGraphics

// Generates an Apple HIG-compliant 1024x1024 PNG icon for im 小明
// Symbol: "俯听 · 微问" — a sculpted frosted-glacier listening arc bowing toward a humble dawn-pearl orb.
// Visual language: Titanium Glacier Liquid Glass (deep glacier cobalt tile + crisp specular rim + subtle warm bounce).

guard CommandLine.arguments.count >= 2 else {
    fputs("Usage: GenerateIcon <output.png>\n", stderr)
    exit(1)
}
let outputPath = CommandLine.arguments[1]

let canvasSize = 1024
let size = CGFloat(canvasSize)
let colorSpace = CGColorSpace(name: CGColorSpace.sRGB)!

guard let ctx = CGContext(
    data: nil,
    width: canvasSize,
    height: canvasSize,
    bitsPerComponent: 8,
    bytesPerRow: 0,
    space: colorSpace,
    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
) else {
    fputs("Failed to create CGContext\n", stderr)
    exit(1)
}

ctx.setAllowsAntialiasing(true)
ctx.setShouldAntialias(true)
ctx.interpolationQuality = .high

func rgba(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat, _ a: CGFloat = 1.0) -> CGColor {
    CGColor(colorSpace: colorSpace, components: [r / 255.0, g / 255.0, b / 255.0, a])!
}

// Apple HIG macOS icon tile inset (824x824 inside 1024x1024, continuous-like corner radius 186)
let tileInset: CGFloat = 100
let tileRect = CGRect(x: tileInset, y: tileInset, width: size - tileInset * 2, height: size - tileInset * 2)
let tileRadius: CGFloat = 186
let tilePath = CGPath(roundedRect: tileRect, cornerWidth: tileRadius, cornerHeight: tileRadius, transform: nil)

// 1. Ambient drop shadow under tile
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -22), blur: 48, color: rgba(7, 19, 38, 0.30))
ctx.addPath(tilePath)
ctx.setFillColor(rgba(20, 48, 92, 1.0))
ctx.fillPath()
ctx.restoreGState()

// 2. Clipped tile interior: Titanium Glacier Cobalt multi-stop gradient
ctx.saveGState()
ctx.addPath(tilePath)
ctx.clip()

let bgColors = [
    rgba(20, 48, 92, 1.0),
    rgba(31, 73, 134, 1.0),
    rgba(57, 119, 194, 1.0),
    rgba(96, 158, 224, 1.0),
] as CFArray
let bgLocations: [CGFloat] = [0.0, 0.26, 0.64, 1.0]
if let bgGradient = CGGradient(colorsSpace: colorSpace, colors: bgColors, locations: bgLocations) {
    ctx.drawLinearGradient(
        bgGradient,
        start: CGPoint(x: tileRect.minX + tileRect.width * 0.88, y: tileRect.minY + tileRect.height * 0.06),
        end: CGPoint(x: tileRect.minX + tileRect.width * 0.12, y: tileRect.minY + tileRect.height * 0.94),
        options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
    )
}

// Top-left soft glacier daylight wash
let washColors = [rgba(255, 255, 255, 0.30), rgba(212, 233, 255, 0.08), rgba(255, 255, 255, 0.0)] as CFArray
if let wash = CGGradient(colorsSpace: colorSpace, colors: washColors, locations: [0.0, 0.48, 1.0]) {
    let washCenter = CGPoint(x: tileRect.minX + tileRect.width * 0.24, y: tileRect.maxY - tileRect.height * 0.16)
    ctx.drawRadialGradient(
        wash,
        startCenter: washCenter,
        startRadius: 0,
        endCenter: washCenter,
        endRadius: tileRect.width * 0.64,
        options: []
    )
}

// Subtle bottom-right depth vignette
let shadeColors = [rgba(7, 20, 42, 0.24), rgba(7, 20, 42, 0.0)] as CFArray
if let shade = CGGradient(colorsSpace: colorSpace, colors: shadeColors, locations: [0.0, 1.0]) {
    let shadeCenter = CGPoint(x: tileRect.minX + tileRect.width * 0.86, y: tileRect.minY + tileRect.height * 0.12)
    ctx.drawRadialGradient(
        shade,
        startCenter: shadeCenter,
        startRadius: 0,
        endCenter: shadeCenter,
        endRadius: tileRect.width * 0.54,
        options: []
    )
}

// Humble Dawn-Pearl Orb center & radius (CoreGraphics y-up coordinates)
let orbCenter = CGPoint(x: 390.46, y: 306.48)
let orbRadius: CGFloat = 69.12

// Restrained warm ambient bounce from the humble orb onto the deep glacier surface
let haloColors = [rgba(255, 229, 163, 0.22), rgba(242, 191, 98, 0.07), rgba(242, 191, 98, 0.0)] as CFArray
if let halo = CGGradient(colorsSpace: colorSpace, colors: haloColors, locations: [0.0, 0.48, 1.0]) {
    ctx.drawRadialGradient(
        halo,
        startCenter: orbCenter,
        startRadius: 0,
        endCenter: orbCenter,
        endRadius: 210,
        options: []
    )
}

// 3. Sculpted Frosted Glacier Grand Listening Arc (10 G2-continuous cubic Beziers)
let arcPath = CGMutablePath()
arcPath.move(to: CGPoint(x: 254.20, y: 575.87))
arcPath.addCurve(
    to: CGPoint(x: 521.79, y: 786.49),
    control1: CGPoint(x: 275.31, y: 701.27),
    control2: CGPoint(x: 397.22, y: 791.03)
)
arcPath.addCurve(
    to: CGPoint(x: 769.44, y: 549.53),
    control1: CGPoint(x: 650.15, y: 781.81),
    control2: CGPoint(x: 762.34, y: 679.54)
)
arcPath.addCurve(
    to: CGPoint(x: 571.04, y: 322.66),
    control1: CGPoint(x: 775.64, y: 435.91),
    control2: CGPoint(x: 691.24, y: 320.76)
)
arcPath.addCurve(
    to: CGPoint(x: 518.75, y: 372.59),
    control1: CGPoint(x: 542.82, y: 322.01),
    control2: CGPoint(x: 519.40, y: 344.36)
)
arcPath.addCurve(
    to: CGPoint(x: 568.68, y: 424.87),
    control1: CGPoint(x: 518.10, y: 400.81),
    control2: CGPoint(x: 540.45, y: 424.22)
)
arcPath.addCurve(
    to: CGPoint(x: 648.81, y: 540.88),
    control1: CGPoint(x: 624.27, y: 429.55),
    control2: CGPoint(x: 654.14, y: 490.61)
)
arcPath.addCurve(
    to: CGPoint(x: 514.96, y: 666.18),
    control1: CGPoint(x: 641.57, y: 609.14),
    control2: CGPoint(x: 581.59, y: 659.95)
)
arcPath.addCurve(
    to: CGPoint(x: 338.79, y: 552.18),
    control1: CGPoint(x: 435.82, y: 673.58),
    control2: CGPoint(x: 368.84, y: 622.71)
)
arcPath.addCurve(
    to: CGPoint(x: 284.66, y: 521.73),
    control1: CGPoint(x: 332.25, y: 528.83),
    control2: CGPoint(x: 308.02, y: 515.20)
)
arcPath.addCurve(
    to: CGPoint(x: 254.20, y: 575.87),
    control1: CGPoint(x: 261.30, y: 528.27),
    control2: CGPoint(x: 247.67, y: 552.51)
)
arcPath.closeSubpath()

// Elevation drop shadow under the listening arc
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -16), blur: 34, color: rgba(7, 21, 44, 0.30))
ctx.addPath(arcPath)
ctx.setFillColor(rgba(244, 249, 255, 1.0))
ctx.fillPath()
ctx.restoreGState()

// Frosted glacier crystal fill + whisper-subtle warm bounce-light kissing the bowing edge
ctx.saveGState()
ctx.addPath(arcPath)
ctx.clip()

let arcColors = [
    rgba(255, 255, 255, 1.0),
    rgba(241, 247, 254, 1.0),
    rgba(210, 228, 248, 1.0),
] as CFArray
if let arcGrad = CGGradient(colorsSpace: colorSpace, colors: arcColors, locations: [0.0, 0.56, 1.0]) {
    ctx.drawLinearGradient(
        arcGrad,
        start: CGPoint(x: 240, y: 830),
        end: CGPoint(x: 780, y: 200),
        options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
    )
}

let kissColors = [rgba(255, 232, 175, 0.24), rgba(245, 202, 116, 0.06), rgba(245, 202, 116, 0.0)] as CFArray
if let kiss = CGGradient(colorsSpace: colorSpace, colors: kissColors, locations: [0.0, 0.56, 1.0]) {
    ctx.drawRadialGradient(
        kiss,
        startCenter: orbCenter,
        startRadius: 0,
        endCenter: orbCenter,
        endRadius: 260,
        options: []
    )
}
ctx.restoreGState()

// Directional top-left specular inner rim along the frosted arc
ctx.saveGState()
ctx.addPath(arcPath)
ctx.clip()
ctx.addPath(arcPath)
ctx.setLineWidth(4.4)
ctx.replacePathWithStrokedPath()
ctx.clip()
let arcRimColors = [rgba(255, 255, 255, 0.92), rgba(255, 255, 255, 0.18), rgba(255, 255, 255, 0.0)] as CFArray
if let arcRimGrad = CGGradient(colorsSpace: colorSpace, colors: arcRimColors, locations: [0.0, 0.58, 1.0]) {
    ctx.drawLinearGradient(
        arcRimGrad,
        start: CGPoint(x: 240, y: 830),
        end: CGPoint(x: 780, y: 200),
        options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
    )
}
ctx.restoreGState()

// 4. The Humble Wisdom Orb (Matte-Luminous Dawn Pearl)
let orbRect = CGRect(
    x: orbCenter.x - orbRadius,
    y: orbCenter.y - orbRadius,
    width: orbRadius * 2,
    height: orbRadius * 2
)
let orbPath = CGPath(ellipseIn: orbRect, transform: nil)

ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -10), blur: 26, color: rgba(8, 21, 41, 0.24))
ctx.addPath(orbPath)
ctx.setFillColor(rgba(246, 210, 128, 1.0))
ctx.fillPath()
ctx.restoreGState()

ctx.saveGState()
ctx.addPath(orbPath)
ctx.clip()
let orbColors = [
    rgba(255, 248, 227, 1.0),
    rgba(246, 210, 128, 1.0),
    rgba(227, 173, 79, 1.0),
] as CFArray
if let orbGrad = CGGradient(colorsSpace: colorSpace, colors: orbColors, locations: [0.0, 0.48, 1.0]) {
    ctx.drawLinearGradient(
        orbGrad,
        start: CGPoint(x: orbRect.minX + orbRect.width * 0.18, y: orbRect.maxY - orbRect.height * 0.12),
        end: CGPoint(x: orbRect.minX + orbRect.width * 0.86, y: orbRect.minY + orbRect.height * 0.10),
        options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
    )
}
ctx.restoreGState()

// Directional top-left specular highlight arc on the orb
ctx.saveGState()
ctx.addPath(orbPath)
ctx.clip()
ctx.addPath(orbPath)
ctx.setLineWidth(4.8)
ctx.replacePathWithStrokedPath()
ctx.clip()
let orbRimColors = [rgba(255, 255, 255, 0.72), rgba(255, 255, 255, 0.10), rgba(255, 255, 255, 0.0)] as CFArray
if let orbRimGrad = CGGradient(colorsSpace: colorSpace, colors: orbRimColors, locations: [0.0, 0.52, 1.0]) {
    ctx.drawLinearGradient(
        orbRimGrad,
        start: CGPoint(x: orbRect.minX + orbRect.width * 0.12, y: orbRect.maxY - orbRect.height * 0.08),
        end: CGPoint(x: orbRect.minX + orbRect.width * 0.84, y: orbRect.minY + orbRect.height * 0.12),
        options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
    )
}
ctx.restoreGState()

// 5. Delicate luminous inner rim on the outer tile (Liquid Glass bevel)
ctx.restoreGState() // exit tile clip

let rimInsetRect = tileRect.insetBy(dx: 2.5, dy: 2.5)
let rimPath = CGPath(roundedRect: rimInsetRect, cornerWidth: tileRadius - 2.5, cornerHeight: tileRadius - 2.5, transform: nil)
ctx.saveGState()
ctx.addPath(rimPath)
ctx.setLineWidth(5)
ctx.replacePathWithStrokedPath()
ctx.clip()
let rimColors = [rgba(255, 255, 255, 0.52), rgba(255, 255, 255, 0.14), rgba(255, 255, 255, 0.14)] as CFArray
if let rimGrad = CGGradient(colorsSpace: colorSpace, colors: rimColors, locations: [0.0, 0.48, 1.0]) {
    ctx.drawLinearGradient(
        rimGrad,
        start: CGPoint(x: rimInsetRect.minX, y: rimInsetRect.maxY),
        end: CGPoint(x: rimInsetRect.maxX, y: rimInsetRect.minY),
        options: []
    )
}
ctx.restoreGState()

guard let cgImage = ctx.makeImage() else {
    fputs("Failed to render icon image\n", stderr)
    exit(1)
}
let rep = NSBitmapImageRep(cgImage: cgImage)
guard let pngData = rep.representation(using: .png, properties: [:]) else {
    fputs("Failed to encode PNG\n", stderr)
    exit(1)
}
try pngData.write(to: URL(fileURLWithPath: outputPath))
print("Generated icon PNG: \(outputPath)")
