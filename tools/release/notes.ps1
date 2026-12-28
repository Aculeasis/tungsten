#requires -Version 7.0
$releaseTagPattern = '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-beta(\.(0|[1-9][0-9]*))?)?$'

function Get-ReleaseNotes([string]$Tag, [string]$Repository, [string[]]$PublishedTags) {
    if ($Tag -cnotmatch $releaseTagPattern) { throw 'Invalid release tag.' }
    $current = [semver]$Tag.Substring(1)
    $target = "refs/tags/$Tag"
    $merged = @(& git tag --merged $target --list 'v*')
    if ($LASTEXITCODE) { throw 'Cannot read release history.' }

    # Stable users need the entire cycle, including changes already in betas.
    $previous = $null
    foreach ($candidate in $merged) {
        if ($candidate -cnotmatch $releaseTagPattern -or $candidate -cnotin $PublishedTags) { continue }
        $version = [semver]$candidate.Substring(1)
        if (!$current.PreReleaseLabel -and $version.PreReleaseLabel) { continue }
        if ($version -lt $current -and (!$previous -or $version -gt $previous)) { $previous = $version }
    }

    $range = $target
    $link = "https://github.com/$Repository/commits/$Tag"
    if ($previous) {
        $range = "refs/tags/v$previous..$target"
        $link = "https://github.com/$Repository/compare/v$previous...$Tag"
    }
    $changes = @(& git log --no-merges '--format=- %s' $range -- ':(top,exclude)AGENTS.md')
    if ($LASTEXITCODE) { throw 'Cannot read release commits.' }
    $footer = "Full changelog: $link"
    if (!$changes.Count) { return $footer }
    return "## What's Changed`n`n" + ($changes -join "`n") + "`n`n$footer"
}
