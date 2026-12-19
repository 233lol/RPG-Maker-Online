Add-Type -AssemblyName System.Drawing
$ErrorActionPreference = "Stop"
$outDir = Join-Path $PSScriptRoot "..\web\admin\public\icons"
New-Item -ItemType Directory -Force -Path $outDir | Out-Null

function New-RoundedPath([float]$x, [float]$y, [float]$w, [float]$h, [float]$r) {
    $path = New-Object System.Drawing.Drawing2D.GraphicsPath
    $d = $r * 2
    $path.AddArc($x, $y, $d, $d, 180, 90)
    $path.AddArc($x + $w - $d, $y, $d, $d, 270, 90)
    $path.AddArc($x + $w - $d, $y + $h - $d, $d, $d, 0, 90)
    $path.AddArc($x, $y + $h - $d, $d, $d, 90, 90)
    $path.CloseFigure()
    return $path
}

function Draw-Icon([string]$path, [int]$size, [bool]$roundedBg, [float]$iconScale, [float]$offset) {
    $bmp = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
    $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $g.Clear([System.Drawing.Color]::Transparent)
    $s = [float]$size / 512.0

    # background gradient
    $fullRect = New-Object System.Drawing.RectangleF(0, 0, 512, 512)
    $bgBrush = New-Object System.Drawing.Drawing2D.LinearGradientBrush($fullRect, [System.Drawing.Color]::FromArgb(255, 139, 154, 255), [System.Drawing.Color]::FromArgb(255, 86, 224, 196), 45.0)
    if ($roundedBg) {
        $bgPath = New-RoundedPath 0 0 512 512 112
        $g.FillPath($bgBrush, $bgPath)
        $bgPath.Dispose()
    } else {
        $g.FillRectangle($bgBrush, $fullRect)
    }
    $bgBrush.Dispose()

    $g.TranslateTransform($offset * $s, $offset * $s)
    $g.ScaleTransform($s * $iconScale, $s * $iconScale)

    # soft highlight
    $hlBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(28, 255, 255, 255))
    $g.FillEllipse($hlBrush, -80, -150, 420, 360)
    $hlBrush.Dispose()

    # gamepad body
    $bodyBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(242, 13, 17, 32))
    $body = New-RoundedPath 86 170 340 198 88
    $g.FillPath($bodyBrush, $body)
    $body.Dispose()
    $bodyBrush.Dispose()

    # d-pad
    $padBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 244, 246, 255))
    $g.FillRectangle($padBrush, 150, 253, 68, 26)
    $g.FillRectangle($padBrush, 171, 232, 26, 68)
    $padBrush.Dispose()

    # action buttons
    $b1 = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 255, 209, 102))
    $g.FillEllipse($b1, 318, 229, 32, 32)
    $b1.Dispose()
    $b2 = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 255, 143, 163))
    $g.FillEllipse($b2, 350, 261, 32, 32)
    $b2.Dispose()
    $b3 = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 127, 231, 208))
    $g.FillEllipse($b3, 286, 261, 32, 32)
    $b3.Dispose()

    # small menu pill
    $menuBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(90, 255, 255, 255))
    $g.FillRectangle($menuBrush, 302, 202, 38, 9)
    $g.FillRectangle($menuBrush, 302, 217, 24, 9)
    $menuBrush.Dispose()

    $g.ResetTransform()
    $g.Dispose()
    $bmp.Save($path, [System.Drawing.Imaging.ImageFormat]::Png)
    $bmp.Dispose()
}

Draw-Icon (Join-Path $outDir "icon-192.png") 192 $true 1.0 0
Draw-Icon (Join-Path $outDir "icon-512.png") 512 $true 1.0 0
Draw-Icon (Join-Path $outDir "icon-maskable-512.png") 512 $false 0.82 46
Draw-Icon (Join-Path $outDir "apple-touch-icon.png") 180 $false 0.82 46
Draw-Icon (Join-Path $outDir "favicon-32.png") 32 $true 1.0 0
Write-Host "Icons written to $outDir"
