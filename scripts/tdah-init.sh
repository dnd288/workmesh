#!/usr/bin/env bash
set -euo pipefail

# Workmesh TDAH Turnkey Repository Initializer
# Usage: ./scripts/tdah-init.sh /path/to/TDAH_Version1.01.doc [repo-dir]

WORKMESH_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

usage() {
  cat <<'EOF'
Usage:
  tdah-init.sh <canon-doc-path> [repo-dir] [--force]

Arguments:
  <canon-doc-path>   Path to source game design document (.doc, .docx, .pdf, .md, .txt)
  [repo-dir]         Target standalone .NET + OpenSpec repo directory
                     (default: ./tdah-mezon-dotnet)
  --force            Allow initializing into an existing non-git directory

Examples:
  ./scripts/tdah-init.sh ~/docs/TDAH_Version1.01.doc /home/mrdnd/src/tdah-mezon-dotnet
EOF
}

FORCE=false
POSITIONAL=()
for arg in "$@"; do
  case "$arg" in
    -h|--help)
      usage
      exit 0
      ;;
    --force)
      FORCE=true
      ;;
    *)
      POSITIONAL+=("$arg")
      ;;
  esac
done

if [[ ${#POSITIONAL[@]} -lt 1 ]]; then
  echo "[error] Missing <canon-doc-path>." >&2
  usage >&2
  exit 1
fi

DOC_INPUT="${POSITIONAL[0]}"
if [[ ! -f "$DOC_INPUT" ]]; then
  echo "[error] Document file not found: $DOC_INPUT" >&2
  exit 1
fi
DOC_ABS="$(cd "$(dirname "$DOC_INPUT")" && pwd)/$(basename "$DOC_INPUT")"

TARGET_INPUT="${POSITIONAL[1]:-$(pwd)/tdah-mezon-dotnet}"
mkdir -p "$TARGET_INPUT"
REPO_DIR="$(cd "$TARGET_INPUT" && pwd)"

if [[ -d "$REPO_DIR/.git" ]]; then
  echo "[error] Git repository already exists at: $REPO_DIR" >&2
  echo "        Refusing to overwrite existing git history. Pass a new [repo-dir]." >&2
  exit 1
fi

if [[ -n "$(ls -A "$REPO_DIR" 2>/dev/null || true)" ]] && [[ "$FORCE" != "true" ]]; then
  echo "[error] Target directory is not empty: $REPO_DIR" >&2
  echo "        Pass --force to scaffold inside a non-empty directory." >&2
  exit 1
fi

echo "[tdah-init] Source doc : $DOC_ABS"
echo "[tdah-init] Target repo: $REPO_DIR"

# --- 1. Directory layout ---
mkdir -p \
  "$REPO_DIR/docs/source" \
  "$REPO_DIR/docs/research" \
  "$REPO_DIR/docs/reports" \
  "$REPO_DIR/data" \
  "$REPO_DIR/src/TDAH.Domain/Core" \
  "$REPO_DIR/tests/TDAH.Domain.Tests" \
  "$REPO_DIR/tests/TDAH.BalanceSim" \
  "$REPO_DIR/openspec/specs" \
  "$REPO_DIR/openspec/changes/archive" \
  "$REPO_DIR/.agents/rules" \
  "$REPO_DIR/.agents/agents" \
  "$REPO_DIR/.agents/skills"

# --- 2. Normalize .doc / .docx / .pdf -> docs/source/<stem>.txt + Markdown TOC ---
DOC_BASE="$(basename "$DOC_ABS")"
DOC_EXT="${DOC_BASE##*.}"
DOC_EXT_LOWER="$(printf '%s' "$DOC_EXT" | tr '[:upper:]' '[:lower:]')"
DOC_STEM="${DOC_BASE%.*}"
SAFE_STEM="$(printf '%s' "$DOC_STEM" | tr ' ' '_' | tr -cd '[:alnum:]._-')"
if [[ -z "$SAFE_STEM" ]]; then
  SAFE_STEM="canon_source"
fi

TXT_PATH="$REPO_DIR/docs/source/${SAFE_STEM}.txt"
TOC_PATH="$REPO_DIR/docs/source/TOC.md"

convert_with_libreoffice() {
  local src="$1"
  local out_dir="$2"
  local lo_bin=""
  if command -v libreoffice >/dev/null 2>&1; then
    lo_bin="libreoffice"
  elif command -v soffice >/dev/null 2>&1; then
    lo_bin="soffice"
  else
    return 1
  fi

  local tmp_profile
  tmp_profile="$(mktemp -d)"
  trap 'rm -rf "$tmp_profile"' RETURN

  "$lo_bin" --headless \
    "-env:UserInstallation=file://$tmp_profile" \
    --convert-to txt:Text \
    --outdir "$out_dir" \
    "$src" >/dev/null 2>&1 || \
  "$lo_bin" --headless \
    "-env:UserInstallation=file://$tmp_profile" \
    --convert-to txt \
    --outdir "$out_dir" \
    "$src" >/dev/null 2>&1 || return 1

  local lo_out="$out_dir/${DOC_STEM}.txt"
  if [[ -f "$lo_out" ]] && [[ "$lo_out" != "$TXT_PATH" ]]; then
    mv -f "$lo_out" "$TXT_PATH"
  fi
  [[ -s "$TXT_PATH" ]]
}

echo "[tdah-init] Normalizing source document ($DOC_EXT_LOWER)..."
CONVERTED=false
case "$DOC_EXT_LOWER" in
  doc|docx|odt|rtf)
    if convert_with_libreoffice "$DOC_ABS" "$REPO_DIR/docs/source"; then
      CONVERTED=true
    elif [[ "$DOC_EXT_LOWER" == "doc" ]] && command -v antiword >/dev/null 2>&1; then
      if antiword "$DOC_ABS" > "$TXT_PATH" 2>/dev/null && [[ -s "$TXT_PATH" ]]; then
        CONVERTED=true
      fi
    elif [[ "$DOC_EXT_LOWER" == "docx" ]] && command -v pandoc >/dev/null 2>&1; then
      if pandoc -f docx -t plain "$DOC_ABS" -o "$TXT_PATH" 2>/dev/null && [[ -s "$TXT_PATH" ]]; then
        CONVERTED=true
      fi
    fi
    ;;
  pdf)
    if command -v pdftotext >/dev/null 2>&1; then
      if (pdftotext -layout "$DOC_ABS" "$TXT_PATH" 2>/dev/null || pdftotext "$DOC_ABS" "$TXT_PATH" 2>/dev/null) && [[ -s "$TXT_PATH" ]]; then
        CONVERTED=true
      fi
    fi
    if [[ "$CONVERTED" != "true" ]]; then
      if convert_with_libreoffice "$DOC_ABS" "$REPO_DIR/docs/source"; then
        CONVERTED=true
      fi
    fi
    ;;
  md|markdown|txt|text)
    cp "$DOC_ABS" "$TXT_PATH"
    if [[ -s "$TXT_PATH" ]]; then
      CONVERTED=true
    fi
    ;;
  *)
    # Attempt LibreOffice first, then raw UTF-8 copy if text
    if convert_with_libreoffice "$DOC_ABS" "$REPO_DIR/docs/source"; then
      CONVERTED=true
    elif grep -Iq . "$DOC_ABS" 2>/dev/null; then
      cp "$DOC_ABS" "$TXT_PATH"
      CONVERTED=true
    fi
    ;;
esac

if [[ "$CONVERTED" != "true" ]] || [[ ! -s "$TXT_PATH" ]]; then
  echo "[error] Failed to extract readable text from $DOC_ABS" >&2
  echo "        Install libreoffice (for .doc/.docx) or pdftotext (for .pdf) and retry." >&2
  exit 1
fi

# Normalize CRLF -> LF and UTF-8 BOM cleanly in-place, then build Markdown TOC index
if command -v python3 >/dev/null 2>&1; then
  python3 - "$TXT_PATH" "$TOC_PATH" "$DOC_BASE" <<'PY'
import pathlib
import re
import sys

txt_path = pathlib.Path(sys.argv[1])
toc_path = pathlib.Path(sys.argv[2])
orig_name = sys.argv[3]

raw = txt_path.read_text(encoding="utf-8", errors="replace")
raw = raw.lstrip("\ufeff").replace("\r\n", "\n").replace("\r", "\n")
lines = [ln.rstrip() for ln in raw.split("\n")]
txt_path.write_text("\n".join(lines) + "\n", encoding="utf-8")

total_lines = len(lines)
word_count = sum(len(ln.split()) for ln in lines)

heading_re = re.compile(
    r"^(?:"
    r"(?:#{1,4}\s+.+)"
    r"|(?:(?:CHƯƠNG|CHUONG|PHẦN|PHAN|KHUNG|MỤC|MUC|PHỤ\s+LỤC|CHAPTER|PART|FRAME|SECTION|APPENDIX)\b.{1,100})"
    r"|(?:[0-9]+(?:\.[0-9]+)+[\.\)]?\s+[^\s].{2,90})"
    r"|(?:[0-9]+[\.\)]\s+[^\s].{2,90})"
    r"|(?:[IVXLC]{1,6}[\.\)]\s+[^\s].{2,90})"
    r")$",
    re.IGNORECASE,
)

entries = []
for idx, ln in enumerate(lines, start=1):
    s = ln.strip()
    if not s or len(s) > 110:
        continue
    is_heading = bool(heading_re.match(s))
    if not is_heading and 5 <= len(s) <= 75 and s.isupper() and any(ch.isalpha() for ch in s):
        prev_blank = idx == 1 or not lines[idx - 2].strip()
        if prev_blank:
            is_heading = True
    if is_heading:
        clean = s.replace("|", "\\|")
        entries.append((idx, clean))

# Deduplicate closely adjacent matches if needed, build ranges
ranges = []
for i, (start_ln, title) in enumerate(entries):
    end_ln = (entries[i + 1][0] - 1) if i + 1 < len(entries) else total_lines
    if end_ln < start_ln:
        end_ln = start_ln
    ranges.append((i + 1, start_ln, end_ln, title))

buf = [
    f"# Source Document TOC: `{orig_name}`",
    "",
    f"- **Normalized Text:** `docs/source/{txt_path.name}`",
    f"- **Total Lines:** {total_lines}",
    f"- **Estimated Words:** {word_count}",
    "",
    "> Agents: read only the specific line range you need (`read_file` with `StartLine`/`EndLine` or `sed -n 'START,ENDp'`) instead of loading the entire document.",
    "",
]

if ranges:
    buf.extend([
        "## Detected Sections",
        "",
        "| # | Lines | Heading |",
        "| ---: | :--- | :--- |",
    ])
    for idx, s_ln, e_ln, title in ranges[:400]:
        buf.append(f"| {idx} | `L{s_ln}-L{e_ln}` | {title} |")
else:
    buf.extend([
        "## Chunked Line Index (250-Line Slices)",
        "",
        "| Slice | Lines | Command |",
        "| ---: | :--- | :--- |",
    ])
    slice_idx = 1
    for s_ln in range(1, total_lines + 1, 250):
        e_ln = min(s_ln + 249, total_lines)
        buf.append(f"| {slice_idx} | `L{s_ln}-L{e_ln}` | `sed -n '{s_ln},{e_ln}p' docs/source/{txt_path.name}` |")
        slice_idx += 1

toc_path.write_text("\n".join(buf) + "\n", encoding="utf-8")
PY
else
  # Pure-POSIX fallback if python3 is absent
  tr -d '\r' < "$TXT_PATH" > "${TXT_PATH}.tmp" && mv -f "${TXT_PATH}.tmp" "$TXT_PATH"
  TOTAL_LINES="$(wc -l < "$TXT_PATH" | tr -d ' ')"
  {
    echo "# Source Document TOC: \`$DOC_BASE\`"
    echo ""
    echo "- **Normalized Text:** \`docs/source/$(basename "$TXT_PATH")\`"
    echo "- **Total Lines:** $TOTAL_LINES"
    echo ""
    echo "## Detected Headings"
    echo ""
    echo "| Line | Heading |"
    echo "| ---: | :--- |"
    grep -nE '^(#{1,4} |(CHƯƠNG|PHẦN|KHUNG|CHAPTER|PART|FRAME|SECTION) |[0-9]+(\.[0-9]+){0,2}[.)] )' "$TXT_PATH" | head -n 300 | while IFS=: read -r ln text; do
      printf '| `L%s` | %s |\n' "$ln" "${text//|/\\|}"
    done
  } > "$TOC_PATH"
fi

cat > "$REPO_DIR/docs/source/CANON_INDEX.md" <<EOF
# TDAH Canon Source Index

- **Original Document:** \`$DOC_BASE\`
- **Normalized Text:** \`docs/source/$(basename "$TXT_PATH")\`
- **Section Index (TOC):** \`docs/source/TOC.md\`

Always cite exact canon passages using Workmesh Evidence keys (\`[ev:...]\`) and verify section line ranges in \`docs/source/TOC.md\`.
EOF

# --- 3. .gitignore ---
cat > "$REPO_DIR/.gitignore" <<'EOF'
# .NET build artifacts
bin/
obj/
TestResults/
*.trx
*.user
*.suo
.vs/

# Workmesh isolated worktrees & runtime mailbox
.worktrees/
.workmesh/
*.log

# OS / Editor
.DS_Store
Thumbs.db
EOF

# --- 4. Pure .NET Solution (TDAH.Domain, TDAH.Domain.Tests, TDAH.BalanceSim) ---
TFM="net9.0"
if command -v dotnet >/dev/null 2>&1; then
  DOTNET_VER="$(dotnet --version 2>/dev/null || echo "")"
  DOTNET_MAJOR="${DOTNET_VER%%.*}"
  if [[ "$DOTNET_MAJOR" =~ ^[0-9]+$ ]] && [[ "$DOTNET_MAJOR" -ge 8 ]]; then
    TFM="net${DOTNET_MAJOR}.0"
  fi
fi

cat > "$REPO_DIR/src/TDAH.Domain/TDAH.Domain.csproj" <<EOF
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>${TFM}</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
    <TreatWarningsAsErrors>true</TreatWarningsAsErrors>
  </PropertyGroup>
</Project>
EOF

cat > "$REPO_DIR/src/TDAH.Domain/Core/Determinism.cs" <<'EOF'
using System.Text.Json;

namespace TDAH.Domain.Core;

/// <summary>
/// Deterministic clock abstraction injected into all domain simulations and ticks.
/// </summary>
public interface IGameClock
{
    DateTimeOffset UtcNow { get; }
    long CurrentTick { get; }
}

/// <summary>
/// Deterministic random number generator abstraction for reproducible combat, forging, and alchemy.
/// </summary>
public interface IGameRng
{
    int NextInt(int minInclusive, int maxExclusive);
    double NextDouble();
}

public sealed class FixedGameClock : IGameClock
{
    public FixedGameClock(DateTimeOffset utcNow, long currentTick = 0)
    {
        UtcNow = utcNow;
        CurrentTick = currentTick;
    }

    public DateTimeOffset UtcNow { get; private set; }
    public long CurrentTick { get; private set; }

    public void AdvanceTicks(long ticks, TimeSpan tickDuration)
    {
        if (ticks < 0) throw new ArgumentOutOfRangeException(nameof(ticks));
        CurrentTick += ticks;
        UtcNow = UtcNow.AddTicks(tickDuration.Ticks * ticks);
    }
}

public sealed class SeededGameRng : IGameRng
{
    private readonly Random _rng;

    public SeededGameRng(int seed)
    {
        Seed = seed;
        _rng = new Random(seed);
    }

    public int Seed { get; }

    public int NextInt(int minInclusive, int maxExclusive) => _rng.Next(minInclusive, maxExclusive);
    public double NextDouble() => _rng.NextDouble();
}

public static class CatalogLoader
{
    private static readonly JsonSerializerOptions JsonOptions = new()
    {
        PropertyNameCaseInsensitive = true,
        ReadCommentHandling = JsonCommentHandling.Skip
    };

    public static T LoadFromFile<T>(string path)
    {
        if (!File.Exists(path))
        {
            throw new FileNotFoundException($"Static game data catalog not found: {path}", path);
        }
        var json = File.ReadAllText(path);
        return JsonSerializer.Deserialize<T>(json, JsonOptions)
            ?? throw new InvalidDataException($"Deserialized null catalog from {path}");
    }
}
EOF

cat > "$REPO_DIR/tests/TDAH.Domain.Tests/TDAH.Domain.Tests.csproj" <<EOF
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>${TFM}</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
    <IsPackable>false</IsPackable>
    <IsTestProject>true</IsTestProject>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Microsoft.NET.Test.Sdk" Version="17.12.0" />
    <PackageReference Include="xunit" Version="2.9.2" />
    <PackageReference Include="xunit.runner.visualstudio" Version="2.8.2" />
  </ItemGroup>
  <ItemGroup>
    <ProjectReference Include="..\..\src\TDAH.Domain\TDAH.Domain.csproj" />
  </ItemGroup>
</Project>
EOF

cat > "$REPO_DIR/tests/TDAH.Domain.Tests/DeterministicFoundationTests.cs" <<'EOF'
using TDAH.Domain.Core;
using Xunit;

namespace TDAH.Domain.Tests;

public class DeterministicFoundationTests
{
    [Fact]
    public void SeededGameRng_WithSameSeed_ProducesIdenticalSequence()
    {
        var a = new SeededGameRng(42);
        var b = new SeededGameRng(42);

        for (var i = 0; i < 25; i++)
        {
            Assert.Equal(a.NextInt(0, 10_000), b.NextInt(0, 10_000));
            Assert.Equal(a.NextDouble(), b.NextDouble());
        }
    }

    [Fact]
    public void FixedGameClock_AdvanceTicks_UpdatesTickAndTimestampDeterministically()
    {
        var start = new DateTimeOffset(2026, 1, 1, 0, 0, 0, TimeSpan.Zero);
        var clock = new FixedGameClock(start, 10);

        clock.AdvanceTicks(5, TimeSpan.FromSeconds(12));

        Assert.Equal(15, clock.CurrentTick);
        Assert.Equal(start.AddSeconds(60), clock.UtcNow);
    }
}
EOF

cat > "$REPO_DIR/tests/TDAH.BalanceSim/TDAH.BalanceSim.csproj" <<EOF
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>${TFM}</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
  </PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\..\src\TDAH.Domain\TDAH.Domain.csproj" />
  </ItemGroup>
</Project>
EOF

cat > "$REPO_DIR/tests/TDAH.BalanceSim/Program.cs" <<'EOF'
using System.Globalization;
using System.Text.Json;
using TDAH.Domain.Core;

namespace TDAH.BalanceSim;

internal static class Program
{
    public static int Main(string[] args)
    {
        var changeId = "baseline";
        var matches = 2000;
        var seed = 202601;
        var outDir = Path.Combine("docs", "reports");

        for (var i = 0; i < args.Length; i++)
        {
            switch (args[i])
            {
                case "--change" when i + 1 < args.Length:
                    changeId = args[++i];
                    break;
                case "--matches" when i + 1 < args.Length && int.TryParse(args[++i], out var m):
                    matches = Math.Max(2000, m);
                    break;
                case "--seed" when i + 1 < args.Length && int.TryParse(args[++i], out var s):
                    seed = s;
                    break;
                case "--out-dir" when i + 1 < args.Length:
                    outDir = args[++i];
                    break;
            }
        }

        var rng = new SeededGameRng(seed);
        var winsA = 0;
        var overflowDetected = false;

        for (var i = 0; i < matches; i++)
        {
            var rollA = rng.NextDouble();
            var rollB = rng.NextDouble();
            if (double.IsNaN(rollA) || double.IsInfinity(rollA) || double.IsNaN(rollB) || double.IsInfinity(rollB))
            {
                overflowDetected = true;
            }
            if (rollA >= rollB)
            {
                winsA++;
            }
        }

        var rateA = Math.Round((double)winsA / matches, 4);
        var rateB = Math.Round(1.0 - rateA, 4);
        var kpi = new
        {
            change_id = changeId,
            matches,
            seed,
            win_rate_min = Math.Min(rateA, rateB),
            win_rate_max = Math.Max(rateA, rateB),
            overflow = overflowDetected
        };

        Directory.CreateDirectory(outDir);
        var kpiPath = Path.Combine(outDir, $"{changeId}.kpi.json");
        var mdPath = Path.Combine(outDir, $"{changeId}.md");

        File.WriteAllText(
            kpiPath,
            JsonSerializer.Serialize(kpi, new JsonSerializerOptions { WriteIndented = true }) + Environment.NewLine
        );

        var md = string.Join(Environment.NewLine, new[]
        {
            $"# Balance Simulation Report: `{changeId}`",
            "",
            $"- **Matches Simulated:** {matches}",
            $"- **Seed:** {seed}",
            $"- **Win Rate Min:** {kpi.win_rate_min.ToString("F4", CultureInfo.InvariantCulture)}",
            $"- **Win Rate Max:** {kpi.win_rate_max.ToString("F4", CultureInfo.InvariantCulture)}",
            $"- **Numeric Overflow:** {overflowDetected.ToString().ToLowerInvariant()}",
            ""
        });
        File.WriteAllText(mdPath, md);

        Console.WriteLine($"[BalanceSim] Wrote {kpiPath} & {mdPath}");
        return 0;
    }
}
EOF

if command -v dotnet >/dev/null 2>&1; then
  (
    cd "$REPO_DIR"
    dotnet new sln -n TDAH --format sln >/dev/null 2>&1 || dotnet new sln -n TDAH >/dev/null 2>&1 || true
    SLN_FILE="$(ls -1 "$REPO_DIR"/TDAH.sln* 2>/dev/null | head -n1 || true)"
    if [[ -n "$SLN_FILE" ]]; then
      dotnet sln "$SLN_FILE" add \
        src/TDAH.Domain/TDAH.Domain.csproj \
        tests/TDAH.Domain.Tests/TDAH.Domain.Tests.csproj \
        tests/TDAH.BalanceSim/TDAH.BalanceSim.csproj >/dev/null 2>&1 || true
    fi
    dotnet build src/TDAH.Domain/TDAH.Domain.csproj --nologo --verbosity quiet >/dev/null 2>&1 || true
    dotnet build tests/TDAH.BalanceSim/TDAH.BalanceSim.csproj --nologo --verbosity quiet >/dev/null 2>&1 || true
  )
fi

# --- 5. OpenSpec Scaffolding ---
if command -v openspec >/dev/null 2>&1; then
  (cd "$REPO_DIR" && openspec init --tools none >/dev/null 2>&1 || true)
fi

if [[ ! -f "$REPO_DIR/openspec/config.yaml" ]]; then
  cat > "$REPO_DIR/openspec/config.yaml" <<'EOF'
schema: spec-driven
context: |
  Project: TDAH Pure .NET Game Engine
  Architecture: Pure C# domain in src/TDAH.Domain (0 external NuGet dependencies), deterministic IGameClock & IGameRng injection, static balance catalogs under data/*.json.
rules:
  proposal:
    - Cite canonical mechanics from docs/source/TOC.md using [ev:...] keys.
    - Respect frame dependency order: 2 -> 4 -> 3 -> 1 -> 5 -> 6 -> 7.
  design:
    - Include a mandatory `### [DECISION LOG]` section resolving every formula, edge case, and constant before TDD implementation.
    - Keep all numeric balance constants in data/*.json rather than hardcoding in C#.
  tasks:
    - Group tasks cleanly under TDD tests first, domain implementation, and BalanceSim verification.
EOF
fi

if [[ ! -f "$REPO_DIR/openspec/project.md" ]]; then
  cat > "$REPO_DIR/openspec/project.md" <<'EOF'
# TDAH Pure .NET OpenSpec Project

- **Domain Core:** `src/TDAH.Domain` (0 external dependencies, deterministic simulation).
- **Test Suite:** `tests/TDAH.Domain.Tests` (`xUnit` TDD).
- **Balance Verification:** `tests/TDAH.BalanceSim` (Monte Carlo >= 2000 matches, KPI `0.38 <= win_rate <= 0.62`, `overflow == false`).
- **Source Canon:** `docs/source/TOC.md`.
EOF
fi

touch "$REPO_DIR/openspec/specs/.gitkeep" \
      "$REPO_DIR/openspec/changes/.gitkeep" \
      "$REPO_DIR/openspec/changes/archive/.gitkeep" \
      "$REPO_DIR/data/.gitkeep" \
      "$REPO_DIR/docs/research/.gitkeep" \
      "$REPO_DIR/docs/reports/.gitkeep"

# --- 6. AGENTS.md, .agents/rules, .agents/agents, .agents/skills ---
cat > "$REPO_DIR/AGENTS.md" <<'EOF'
# TDAH Pure .NET — Agent Operating Contract

This repository is orchestrated by **Workmesh** (`playbooks/spec-driven-code-factory.yaml`).

## Non-Negotiable Architecture Rules
1. **Pure .NET Domain (`src/TDAH.Domain`):** Zero external NuGet dependencies. All game logic must be deterministic via injected `IGameClock` and `IGameRng` (`src/TDAH.Domain/Core/Determinism.cs`).
2. **Externalized Static Data (`data/*.json`):** Never hardcode combat formulas, realm curves, forging tiers, alchemy recipes, or boss tables inside C# classes. Load them via `CatalogLoader` / data contracts.
3. **Source Truth (`docs/source/TOC.md`):** Always look up the section line range in `docs/source/TOC.md` first and read only the needed lines. Cite evidence via `[ev:...]` keys when running inside Workmesh.
4. **OpenSpec Discipline:** Every frame change lives under `openspec/changes/<change_id>/` (`proposal.md`, `specs/`, `design.md` containing `### [DECISION LOG]`, and `tasks.md`). Never edit `openspec/specs/` manually prior to archive.
5. **7-Frame Dependency Order:** `2 (character-progression)` → `4 (forging)` → `3 (combat-engine)` → `1 (world-clock)` → `5 (alchemy)` → `6 (world-guilds)` → `7 (endgame)`.
6. **Workmesh Step Protocol:** Read `.workmesh/context.json`, report findings/messages/artifacts via `workmesh step ...`, and honor `.workmesh/FINISH_REQUESTED` if present.

## Verification Commands
- Validate OpenSpec: `openspec validate <change_id>` (or `workmesh step validate-openspec --change <change_id>`)
- Run TDD suite: `dotnet test --nologo --verbosity minimal`
- Run Balance Sim: `dotnet run --project tests/TDAH.BalanceSim -- --change <change_id> --matches 2000`
EOF

cat > "$REPO_DIR/.agents/rules/dotnet-engine.md" <<'EOF'
# Rule: Pure .NET Deterministic Engine

- `src/TDAH.Domain` MUST compile with `TreatWarningsAsErrors=true` and ZERO third-party NuGet dependencies.
- Never call `DateTime.UtcNow`, `DateTimeOffset.Now`, or `Random.Shared` inside `TDAH.Domain`; always inject `IGameClock` and `IGameRng`.
- Guard arithmetic against integer/floating overflow and NaN/Infinity; enforce explicit clamping on percentages, rates, and stat modifiers.
- Keep static balance data in `data/*.json` with explicit schema validation tests in `tests/TDAH.Domain.Tests`.
- Every PR / frame worktree must pass `dotnet test --nologo --verbosity minimal` before merge.
EOF

cat > "$REPO_DIR/.agents/agents/lore-researcher.md" <<'EOF'
# Agent Role: Lore & Canon Researcher (`@researcher`)
- Read `docs/source/TOC.md` to locate exact canon sections for `{{item.change_id}}`.
- Cross-check terminology, realm names, formulas, and constraints.
- Output `docs/research/<change_id>.md` citing `[ev:...]` keys and separating confirmed canon from `[NEED_VERIFY]` gaps.
EOF

cat > "$REPO_DIR/.agents/agents/data-extractor.md" <<'EOF'
# Agent Role: Static Catalog Extractor (`@extractor`)
- Extract numeric tables and entity catalogs from `docs/source/` into clean, schema-consistent `data/*.json` files.
- Preserve Vietnamese/original canonical identifiers and verify zero missing rows or malformed JSON.
EOF

cat > "$REPO_DIR/.agents/agents/game-designer.md" <<'EOF'
# Agent Role: Game Designer & OpenSpec Architect (`@designer`)
- Author `openspec/changes/<change_id>/{proposal.md,specs/,design.md,tasks.md}`.
- Resolve every ambiguity in `### [DECISION LOG]` inside `design.md` with explicit rationale and math bounds.
EOF

cat > "$REPO_DIR/.agents/agents/dotnet-dev.md" <<'EOF'
# Agent Role: Pure .NET TDD Engineer (`@dev`)
- Implement failing xUnit tests in `tests/TDAH.Domain.Tests` first, then clean domain code in `src/TDAH.Domain`.
- Inject `IGameClock` and `IGameRng`; load constants from `data/*.json`.
EOF

cat > "$REPO_DIR/.agents/agents/balance-qa.md" <<'EOF'
# Agent Role: Monte Carlo Balance QA (`@qa`)
- Update and run `tests/TDAH.BalanceSim` for `>= 2000` matches.
- Verify KPI gates: `win_rate_min >= 0.38`, `win_rate_max <= 0.62`, and `overflow == false` in `docs/reports/<change_id>.kpi.json`.
EOF

write_skill() {
  local slug="$1"
  local desc="$2"
  local body="$3"
  local dir="$REPO_DIR/.agents/skills/$slug"
  mkdir -p "$dir"
  cat > "$dir/SKILL.md" <<EOF
---
name: $slug
description: $desc
---
$body
EOF
}

write_skill "game-design" \
  "TDAH game mechanics specification, progression curves, and OpenSpec design authoring." \
  "# Game Design Skill
1. Read relevant sections via \`docs/source/TOC.md\`.
2. Specify deterministic state transitions, invariants, and edge cases in \`openspec/changes/<change_id>/design.md\`.
3. Record all self-resolved formulas and missing-constant decisions under \`### [DECISION LOG]\`."

write_skill "game-design-review" \
  "Adversarial review of OpenSpec game designs against TDAH canon and BalanceSim constraints." \
  "# Game Design Review Skill
1. Check every formula and constant in \`design.md\` against \`docs/source/TOC.md\` and \`data/*.json\`.
2. Flag hardcoded magic numbers, unchecked overflow risks, or cyclic frame dependencies as \`MUST_FIX\` or \`HALLUCINATION\`."

write_skill "game-economy" \
  "Progression, forging, alchemy, and guild economy modeling without runaway inflation or overflow." \
  "# Game Economy Skill
1. Express resource sinks, sources, drop rates, and crafting probability curves in \`data/*.json\`.
2. Verify conservation/cap bounds across tier upgrades so late-game multipliers cannot overflow."

write_skill "architecture-patterns" \
  "Pure .NET clean domain modeling with deterministic dependency injection and zero external dependencies." \
  "# Architecture Patterns Skill
1. Keep \`src/TDAH.Domain\` free of third-party NuGet dependencies and side-effecting I/O.
2. Separate immutable static catalog DTOs (\`data/*.json\`) from mutable runtime state and pure domain services."

write_skill "test-driven-development" \
  "Red-green-refactor xUnit TDD discipline for Pure .NET domain modules." \
  "# Test-Driven Development Skill
1. Write failing xUnit tests covering invariants, boundary values, and determinism first.
2. Implement minimal clean C# to pass \`dotnet test --nologo --verbosity minimal\` before refactoring."

write_skill "systematic-debugging" \
  "Root-cause triage for failing dotnet tests, spec mismatches, and balance regressions." \
  "# Systematic Debugging Skill
1. Reproduce the failing test or simulation seed deterministically.
2. Distinguish implementation/test bugs (\`code_bug\`) from flawed spec formulas (\`spec_flaw\`) before editing."

write_skill "openspec-propose" \
  "Create OpenSpec change artifacts (proposal.md, specs/, design.md, tasks.md) under openspec/changes/<id>." \
  "# OpenSpec Propose
Create \`proposal.md\`, delta \`specs/\`, \`design.md\` (with \`### [DECISION LOG]\`), and \`tasks.md\` under \`openspec/changes/<change_id>/\`."

write_skill "openspec-explore" \
  "Explore canon docs and existing domain models before proposing an OpenSpec change." \
  "# OpenSpec Explore
Inspect \`docs/source/TOC.md\`, existing \`openspec/specs/\`, and \`src/TDAH.Domain\` before locking design decisions."

write_skill "openspec-apply-change" \
  "Implement approved OpenSpec tasks cleanly in TDD order." \
  "# OpenSpec Apply Change
Follow \`openspec/changes/<change_id>/tasks.md\` sequentially, keeping \`TDAH.Domain\` pure and tests passing."

write_skill "openspec-verify-change" \
  "Verify implementation fidelity against OpenSpec specs, design.md, and test gates." \
  "# OpenSpec Verify Change
Check every requirement in \`openspec/changes/<change_id>/specs/\` has matching xUnit tests and clean \`dotnet test\` output."

write_skill "openspec-archive-change" \
  "Archive completed OpenSpec changes cleanly into openspec/changes/archive/ and update specs." \
  "# OpenSpec Archive Change
Run \`openspec archive <change_id> --yes\` when \`openspec\` CLI is present after all gates and tests pass."

write_skill "openspec-tdd-worker" \
  "Pure TDD and OpenSpec discipline for isolated Workmesh git_worktree execution." \
  "# OpenSpec TDD Worker
1. Read \`.workmesh/context.json\` first.
2. Never edit \`openspec/specs/\` directly outside archive.
3. Persist progress with \`workmesh step\` and respect \`.workmesh/FINISH_REQUESTED\`."

write_skill "citation-discipline" \
  "Strict [ev:...] evidence citation discipline and Fact vs Assumption separation." \
  "# Citation Discipline
Cite every factual claim from canon/evidence with \`[ev:<key>]\` and mark unverified items with \`[NEED_VERIFY]\`."

write_skill "adversarial-reviewer" \
  "Cross-model adversarial reviewer checking artifacts against raw canon and code." \
  "# Adversarial Reviewer
Inspect primary sources first, log structured findings (\`HALLUCINATION\`, \`MUST_FIX\`, \`RISK\`, \`JUDGMENT_CALL\`), and cite \`[ev:...]\`."

# --- 7. Initial Git Commit on main ---
echo "[tdah-init] Initializing git repository on branch 'main'..."
(
  cd "$REPO_DIR"
  git init -b main >/dev/null 2>&1 || { git init >/dev/null && git checkout -B main >/dev/null; }
  if [[ -z "$(git config user.name 2>/dev/null || true)" ]]; then
    git config user.name "Workmesh TDAH Init"
  fi
  if [[ -z "$(git config user.email 2>/dev/null || true)" ]]; then
    git config user.email "workmesh@local"
  fi
  git add -A
  git commit -m "chore(init): scaffold TDAH pure .NET + OpenSpec repository" >/dev/null
)

# --- 8. Safe remote / GitHub auto-factory label check (never fail if local/offline) ---
ORIGIN_URL="$(git -C "$REPO_DIR" remote get-url origin 2>/dev/null || true)"
if [[ -n "$ORIGIN_URL" ]] && [[ "$ORIGIN_URL" == *"github.com"* ]] && command -v gh >/dev/null 2>&1; then
  if gh auth status >/dev/null 2>&1; then
    (cd "$REPO_DIR" && gh label create auto-factory \
      --color 1D76DB \
      --description "Automated Workmesh spec-driven-code-factory batch item" \
      --force >/dev/null 2>&1) || \
      echo "[warn] Could not create GitHub label 'auto-factory' (offline or permissions); continuing."
  else
    echo "[info] GitHub CLI not authenticated; skipping 'auto-factory' label creation."
  fi
else
  echo "[info] Local-only/offline repository (no GitHub 'origin' remote); skipping 'auto-factory' label."
fi

# --- 9. Clean summary & exact Workmesh intake commands ---
INIT_SHA="$(git -C "$REPO_DIR" rev-parse --short HEAD)"
cat <<EOF

[tdah-init] Initialization complete!
  Repo Path    : $REPO_DIR
  Branch / SHA : main @ $INIT_SHA
  Canon Text   : docs/source/$(basename "$TXT_PATH")
  Canon TOC    : docs/source/TOC.md
  .NET Core    : TDAH.sln ($TFM)
  OpenSpec     : openspec/ (config.yaml, specs/, changes/)
  Agent Pack   : AGENTS.md + .agents/{rules,agents,skills}/

Next Steps — Launch Workmesh Intake:
  1) Start Workmesh server:
       cd $WORKMESH_ROOT
       ./start.sh --tailscale

  2) Open Workmesh Web UI:
       Localhost : http://127.0.0.1:3090
       Tailscale : http://100.76.162.19:3090

  3) Or launch the 7-Frame Batch Factory via curl:
       python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); d["repoPath"]=sys.argv[2]; print(json.dumps(d))' \\
         $WORKMESH_ROOT/examples/tdah-intake.json "$REPO_DIR" | \\
         curl -sS -X POST http://127.0.0.1:3090/api/rooms \\
           -H "Content-Type: application/json" \\
           -d @-
EOF
