# Offline scene schedules for swkit

> Supporting research for CHG-002, written by GPT-6.2-Sol (Codex, high effort) on 2026-11-29 at the planner's request. It informs `plan.md`; where the two differ, the plan is authoritative.

Research snapshot, 29 November 2026. The target is the Go 1.27.1 process on Linux/ARMv7 and macOS. The existing scene activation path accepts an explicit state, serializes application, and cancels pending steps from the previous activation. The proposed scheduler can use that path and leave relative delays inside each scene state under the existing scene engine. [Repository Go version](/Users/hubert/go/src/swkit/go.mod:3), [scene activation entry point](/Users/hubert/go/src/swkit/state_provider.go:770), [scene execution model](/Users/hubert/go/src/swkit/scene.go:45).

**Recommendation.** Implement a small standard-library solar calculator using the NOAA worksheet’s Meeus equations and a bracketed altitude crossing. Require explicit coordinates for solar rules and interpret all schedules in the controller’s local time zone. Store a short `When` expression and optional weekday array on each state’s schedule entry. Use one capped wall-clock scheduler, skip missing civil or solar events, and allow up to five minutes of catch-up during a running process.

## 1. Sunrise and sunset computation

### Packages and tradeoffs

Sizes below are physical production Go source lines unless identified as GitHub’s LOC count, which excludes some comments and blank lines. A Go tag and a GitHub release are separate. Dates shown are the latest versions or history I could verify in the linked sources. **UNVERIFIED** marks missing upstream or empirical evidence.

| Option | API and missing events | Size, licensing, dependencies, maintenance |
| --- | --- | --- |
| In-repo NOAA/Meeus-lite | A local-date window plus north/east decimal coordinates and altitude threshold yields UTC crossings. Use independent rise/set presence flags. Skip individual absent events, including a full day above or below the threshold. | Estimate **100–150 production LOC** for solar math and root finding, excluding civil-date resolution, the scheduler and tests. Pure `math` and `time`, zero external modules, no cgo. Write an original implementation of the published formulas and attribute NOAA and Meeus. It brings no third-party source-code license. The tracked tree has no top-level license file. NOAA has retired active support for its calculator. [NOAA calculation details](https://gml.noaa.gov/grad/solcalc/calcdetails.html), [NOAA solar geometry](https://gml.noaa.gov/grad/solcalc/solareqns.PDF), [EPA worksheet algorithm description](https://qed.epa.gov/hms/meteorology/solarcalculator/algorithms/) |
| `github.com/nathan-osman/go-sunrise` | `SunriseSunset(lat, lon, year, month, day)` returns two UTC `time.Time` values. Both are Go zero times in polar day or night. `TimeOfElevation` also supports a threshold in degrees and returns two zero times when it cannot reach that threshold. The public pair API does not distinguish continuous daylight from night or return a single boundary. | MIT. Latest verified tag `v1.1.0`, 2022-08-28, with no GitHub Release entry. Thirteen short production files, approximately 250 physical lines. Exact total at the tag is **UNVERIFIED**. No required modules or non-stdlib imports. A reasonable small dependency if minute-scale model errors and a paired event API are acceptable. [Tag and API](https://pkg.go.dev/github.com/nathan-osman/go-sunrise@v1.1.0), [tags](https://github.com/nathan-osman/go-sunrise/tags), [manifest](https://raw.githubusercontent.com/nathan-osman/go-sunrise/v1.1.0/go.mod), [missing-event source](https://raw.githubusercontent.com/nathan-osman/go-sunrise/v1.1.0/sunrise.go) |
| `github.com/sixdouglas/suncalc` | `GetTimes(date, lat, lon)` returns a map of named events, including dawn and dusk, in UTC. `GetTimesWithObserver` accepts height and a result location. It selects a solar cycle from the input instant, so use an appropriate daytime anchor and check the returned civil dates. On a missing crossing the map still has the event key. The code casts the NaN from an out-of-domain `acos` to `int64` and only checks for a sentinel corresponding to the minimum integer. This yields Go zero when that sentinel matches. A local Go 1.27.4 darwin/arm64 conversion probe produced Unix epoch instead of the sentinel, so a caller cannot rely on `IsZero` alone. The actual library result on Linux/ARMv7 is **UNVERIFIED**. [Go numeric conversions](https://go.dev/ref/spec#Conversions_between_numeric_types) | BSD-2-Clause, `v0.0.0-20250114185126-291b1938b70c` (2025-01-14), no verified tagged release. **431 lines / 347 LOC** in the main source, including Moon calculations. No required modules. [Package](https://pkg.go.dev/github.com/sixdouglas/suncalc@v0.0.0-20250114185126-291b1938b70c), [source](https://github.com/sixdouglas/suncalc/blob/master/suncalc.go), [manifest](https://github.com/sixdouglas/suncalc/blob/master/go.mod), [releases](https://github.com/sixdouglas/suncalc/releases) |
| `github.com/kelvins/sunrisesunset` | `GetSunriseSunset(lat, lon, utcOffset, date) (rise, set, err)`, also available on `Parameters`. The numeric UTC offset drives the calculation and `date.Location()` drives returned times. An offset mismatch or a DST transition needs caller care. The source validates inputs, then minimizes residuals without handling NaN from an impossible hour angle. When all samples are NaN, both indexes stay zero and it can return **local midnight twice with nil error**. | MIT, untagged snapshot `4d545fa` dated 2023-04-19, when the repo was archived. **424 lines / 365 LOC**. No Go module manifest at that snapshot per the Go package index. Imports only `errors`, `math`, `time`. It allocates multiple 86,400-element arrays per calculation. [Go package](https://pkg.go.dev/github.com/kelvins/sunrisesunset), [source](https://github.com/kelvins/sunrisesunset/blob/master/sunrisesunset.go), [archive and commit history](https://github.com/kelvins/sunrisesunset/commits/master/) |
| `github.com/soniakeys/meeus/v3` | `rise.ApproxTimes` and `rise.Times` take an observer position, standard altitude, sidereal time, and right ascension/declination. The refined path takes three days of equatorial coordinates and ΔT. Results are `unit.Time` offsets, so the caller owns ephemerides, units, longitude convention and civil-date mapping. The API returns `rise.ErrorCircumpolar` when the daily pair does not exist. `rise.Stdh0Solar` is about −50′. | MIT, verified v3 module tag `v3.0.1` (2018-05-10). `rise.go` is **189 lines** on the inspected v3 branch, plus the relevant solar, sidereal, Julian-date and interpolation packages. Exact imported-closure LOC at the tag is **UNVERIFIED**. The v3 manifest requires `soniakeys/unit v1.0.0` and `soniakeys/sexagesimal v1.0.0`. `unit` supplies the runtime types and `sexagesimal` is used by upstream tests. The root module covers dozens of astronomy chapters. [Rise API](https://pkg.go.dev/github.com/soniakeys/meeus/v3/rise), [rise source](https://raw.githubusercontent.com/soniakeys/meeus/master/v3/rise/rise.go), [v3 manifest](https://raw.githubusercontent.com/soniakeys/meeus/master/v3/go.mod) |
| `github.com/hebcal/noaa-go` | `NewNOAACalculator()` plus a `GeoLocation` and `GetUTCSunrise` / `GetUTCSunset`. Each returns decimal UTC hours and a NaN for a missing event. It also exposes a higher-precision `MeeusCalculator` with a truncated VSOP87 model, adjustable assumptions and optional horizon dip. The adapter must reconstruct dates for wrapped UTC hours. | Most promising dependency for the NOAA method itself. `v1.0.0`, 2026-07-06, Go 1.18 manifest with no third-party requirements. LGPL-2.1 family in the tagged package metadata, with upstream describing the KosherJava-derived code as LGPL 2.1. Review distribution obligations before bundling it in a static Go build. **At least 1,367 physical lines** in the NOAA, Meeus, VSOP87 and geolocation files alone (380 + 471 + 248 + 268), plus shared API and helpers. [Tagged API and license](https://pkg.go.dev/github.com/hebcal/noaa-go@v1.0.0), [upstream methods](https://github.com/hebcal/noaa-go), [manifest](https://github.com/hebcal/noaa-go/blob/main/go.mod), [NOAA source](https://github.com/hebcal/noaa-go/blob/main/noaacalculator.go), [Meeus source](https://github.com/hebcal/noaa-go/blob/main/meeuscalculator.go), [VSOP87 source](https://github.com/hebcal/noaa-go/blob/main/vsop87.go), [geolocation source](https://github.com/hebcal/noaa-go/blob/main/geolocation.go) |

### What minute-level accuracy means

I compared 672 site-days (1,344 events) against NOAA’s minute-rounded annual output. The sample uses days 1–28 of each month at 52.917°N, 3.583°W in 2024 and 51.5074°N, 0.1278°W in 2026. I converted the table’s Europe/London wall times to UTC using the event-date offset. The calculations were an independent JavaScript arithmetic check of the published equations and the relevant Go source paths, with height zero. For SunCalc I used 12:00 UTC as input and for Kelvins I matched the UTC second grid near each root. Go package execution and Raspberry Pi timing are **UNVERIFIED**. The comparison measures model agreement with NOAA, and the results for the UK latitudes are a proxy for Poland. [NOAA annual table, 52.917°N](https://gml.noaa.gov/grad/solcalc/table.php?lat=52.917&lon=-3.583&year=2024), [NOAA annual table, 51.5074°N](https://gml.noaa.gov/grad/solcalc/table.php?lat=51.5074&lon=-0.1278&year=2026).

| Calculation | Median absolute error | 95th percentile | Largest observed | Expected fit around 50–54°N |
| --- | ---: | ---: | ---: | --- |
| NOAA worksheet solar coordinates plus altitude root | 0.25 min | 0.48 min | 0.52 min | About a minute for the standard modeled horizon. |
| Nathan Osman, sunrise equation | 0.49 min | 1.55 min | 2.12 min | Usually around a minute, with errors around two minutes possible. |
| Sixdouglas SunCalc, simplified solar transit | ~1.3 min | ~2.9 min | 3.61 min | A few minutes, with an additional date-selection hazard if the input instant selects a neighboring solar cycle. |
| Kelvins, NOAA worksheet second-grid search | ~0.25 min | ~0.48 min | 0.52 min | About a minute for ordinary dates with matched time zone and offset. |
| NOAA short fractional-year approximation, coefficients evaluated at 12:00 UTC | ~1.6 min | ~3.2 min | 4.11 min | A few minutes. The short NOAA PDF has a different declination and equation-of-time approximation from the calculator. [NOAA short equations](https://gml.noaa.gov/grad/solcalc/solareqns.PDF) |
| Sonia Keys, Meeus Ch. 15 refined | — | — | — | Order of a minute with suitable apparent solar coordinates, threshold, sidereal time and time-scale inputs. This is an inference. A package-level minute error is **UNVERIFIED**. [Rise API](https://pkg.go.dev/github.com/soniakeys/meeus/v3/rise) |
| Hebcal, NOAA or refined Meeus | — | — | — | About one minute for its NOAA model per upstream. Refined Meeus improves the solar position, while horizon assumptions still dominate the observed event. A package-level minute error for either mode is **UNVERIFIED**. [Upstream accuracy notes](https://github.com/hebcal/noaa-go) |

NOAA describes theoretical rise/set accuracy within one minute at latitudes through ±72° and about ten minutes beyond. Pressure, temperature and the local horizon can shift the observed event by several minutes, especially at high latitudes with a shallow crossing. The compact in-repo calculation delivers the accuracy that matters here, supports civil twilight with the same function, and gives swkit direct control over independent missing events and date handling. [NOAA accuracy and limitations](https://gml.noaa.gov/grad/solcalc/calcdetails.html), [USNO rise and set definitions](https://aa.usno.navy.mil/faq/RST_defs).

### Exact recommended algorithm

Use the NOAA worksheet’s solar declination and equation-of-time model. The formulas below use Gregorian UTC, seconds since the Unix epoch including the fractional part if needed, north-positive latitude, east-positive longitude and degrees unless specified. Define `sinD(x) = sin(πx/180)`, `cosD` and `tanD` analogously, and `deg(x) = 180x/π`. `E` is in minutes. Normalizing periodic angles is optional for contemporary dates. [NOAA calculator and workbook](https://gml.noaa.gov/grad/solcalc/calcdetails.html), [NOAA horizon geometry](https://gml.noaa.gov/grad/solcalc/solareqns.PDF), [worksheet formula transcription](https://github.com/kelvins/sunrisesunset/blob/master/sunrisesunset.go).

```text
JD  = 2440587.5 + unixSeconds/86400
T   = (JD - 2451545.0)/36525
L   = mod360(280.46646 + T*(36000.76983 + 0.0003032*T))
M   = 357.52911 + T*(35999.05029 - 0.0001537*T)
e   = 0.016708634 - T*(0.000042037 + 0.0000001267*T)
C   = sinD(M)*(1.914602 - T*(0.004817 + 0.000014*T))
      + sinD(2*M)*(0.019993 - 0.000101*T) + 0.000289*sinD(3*M)
Ω   = 125.04 - 1934.136*T
λ   = L + C - 0.00569 - 0.00478*sinD(Ω)
ε₀  = 23 + (26 + (21.448 - T*(46.815 + T*(0.00059 - 0.001813*T)))/60)/60
ε   = ε₀ + 0.00256*cosD(Ω)
δ   = deg(asin(sinD(ε)*sinD(λ)))
y   = tanD(ε/2)^2
E   = 4*deg(y*sinD(2*L) - 2*e*sinD(M) + 4*e*y*sinD(M)*cosD(2*L)
      - 0.5*y*y*sinD(4*L) - 1.25*e*e*sinD(2*M))

U   = UTC minutes since midnight, including seconds
H   = (U + E + 4*longitude - 720)/4
f   = sinD(latitude)*sinD(δ) + cosD(latitude)*cosD(δ)*cosD(H) - sinD(h₀)
```

1. Take the requested local civil date and find the UTC interval or intervals that map to it. Use the actual offset history, so the typical day can be 23, 24 or 25 hours long. A skipped civil date has an empty interval. Evaluate the formula at absolute instants across these intervals. This handles east/west longitude, local dates that span two UTC dates and the antimeridian.
2. Evaluate `f` on a 15-minute grid plus the exact interval endpoints. Refine any sign change by bisection to one second. Increasing means rise/dawn and decreasing means set/dusk.
3. Add a check for grazing events between grid samples. On the same grid, estimate `f′(t)` with the central one-second difference `(f(t+1s)-f(t-1s))/2s`. Where the derivative changes sign, bisect that derivative, insert the extremum in the ordered sample list and examine both neighboring subintervals for a crossing. Include just-outside endpoint derivative samples to resolve a crossing at midnight. Require a true sign change so a tangent alone produces no event. Deduplicate roots and include the start while excluding the end of each date interval. The civil-date layer can select the first crossing in each direction if an unusual civil day contains more than one. The derivative refinement is a proposed numerical safeguard. Its behavior in pathological near-tangent cases is **UNVERIFIED** and should have targeted unit coverage.
4. Return a presence flag per direction. With no crossing, a consistently positive `f` is continuous light for that threshold and a consistently negative value is continuous darkness. The scheduler can skip regardless of which state occurs. This avoids division by `cos(latitude)` at the poles. A transition into or out of a polar season can produce only one crossing on a particular date.

The familiar closed-form sunrise equation uses `q = (sinD(h₀) − sinD(latitude) sinD(δ))/(cosD(latitude) cosD(δ))` and `H₀ = deg(acos(q))`. With fixed `δ` and `E`, UTC minutes are `720 − 4(longitude + H₀) − E` for sunrise and `720 − 4(longitude − H₀) − E` for sunset. When the denominator is positive, `q > 1` means below the threshold all day and `q < −1` means above it in that fixed-declination model. A two-pass calculator can recompute the ephemerides at each provisional event. The bracketed altitude version evaluates the same geometry with time-varying declination and equation of time, and naturally expresses a date with one crossing. [NOAA rise/set formulas](https://gml.noaa.gov/grad/solcalc/solareqns.PDF), [USNO notes on computing rise/set](https://aa.usno.navy.mil/faq/rs_algor).

### Authoritative UTC regression vectors

Use signed decimal degrees and `h₀ = −0.833°`. Input date is the date at the indicated site. Outputs are UTC, same UTC date unless indicated. Compare instants with **±60 seconds** to allow source minute rounding and small differences between models. The prototype’s crossings checked against the rows below pass that tolerance. NOAA states its annual table is in local time, so the UK summer/early autumn values below have one hour subtracted. The USNO paper outputs specify fixed standard time or Universal Time. The NOAA Honolulu output uses UTC−10, so the sunset is on the following UTC date. [NOAA UK 2024](https://gml.noaa.gov/grad/solcalc/table.php?lat=52.917&lon=-3.583&year=2024), [NOAA London 2026](https://gml.noaa.gov/grad/solcalc/table.php?lat=51.5074&lon=-0.1278&year=2026), [NOAA Honolulu 2025](https://gml.noaa.gov/grad/solcalc/tmp/solcalc_6a047b4499524.pdf?time=1778678598), [USNO Norway table, archived copy](https://www.hallingdalflyklubb.no/soltabell.pdf), [USNO Florida table, archived copy](https://aj4co.org/AJ4CO%20Documentation%20Archive/USNO%20Sunrise%20-%20Sunset/2025.pdf).

| Source and civil date | Latitude | Longitude | Sunrise UTC | Sunset UTC |
| --- | ---: | ---: | --- | --- |
| NOAA UK, 2024-02-29 | 52.917 | −3.583 | 07:03 | 17:52 |
| NOAA UK, 2024-03-20 | 52.917 | −3.583 | 06:16 | 18:28 |
| NOAA UK, 2024-06-21 | 52.917 | −3.583 | 03:49 | 20:44 |
| NOAA UK, 2024-09-22 | 52.917 | −3.583 | 06:01 | 18:12 |
| NOAA UK, 2024-12-21 | 52.917 | −3.583 | 08:25 | 16:00 |
| NOAA London, 2026-06-21 | 51.5074 | −0.1278 | 03:43 | 20:22 |
| NOAA Honolulu, 2025-06-21 | 21.3 | −157.85 | 15:50 | 2025-06-22 05:16 |
| USNO Norway, 2006-03-20 | 60 + 47/60 | 9 + 3/60 | 05:26 | 17:38 |
| USNO Norway, 2006-06-21 | 60 + 47/60 | 9 + 3/60 | 01:50 | 21:01 |
| USNO Norway, 2006-12-21 | 60 + 47/60 | 9 + 3/60 | 08:34 | 14:10 |
| USNO Florida, 2025-01-21 | 29 + 50/60 | −(82 + 37/60) | 12:25 | 22:59 |

Also test Tromsø at about (69.6492, 18.9553) on 2026-06-21 and 2026-12-21. The prototype finds neither official event on either date, and finds civil dawn and dusk in December. These are computed edge-case expectations. A live USNO response for the Tromsø or Warsaw dates was **UNVERIFIED** because the dynamic API request was unavailable. The authoritative rows above come from the published NOAA and USNO outputs. NOAA’s legacy calculator may show the nearest prior and next events in polar conditions. Those dates should never be carried into the current day’s rule. [USNO daily API](https://aa.usno.navy.mil/data/api.html), [NOAA polar behavior](https://gml.noaa.gov/grad/solcalc/sunrise.html).

## 2. Location configuration

| Option | Offline impact and semantics |
| --- | --- |
| Explicit decimal coordinates | Two numbers per installation, no dataset or network. Both must be present for a solar schedule, with inclusive ranges `[-90, 90]` and `[-180, 180]`. Distinguish a missing value from valid zero. Three decimal places are ample for minute-level scheduling. The location need not be a city. |
| IANA `zone1970.tab` | A few hundred representative points. The data files are public domain and the snapshot checked was tzdb **2026f**. Column 2 is signed ISO 6709-style degrees/minutes or degrees/minutes/seconds. Column 3 identifies a time zone. It can supply an explicitly chosen representative-city preset, with country or zone disambiguation, and it covers far fewer cities than a gazetteer. The system’s compiled time-zone files are sufficient for clock rules and may ship without this table. [IANA table](https://data.iana.org/time-zones/tzdb/zone1970.tab), [version](https://data.iana.org/time-zones/tzdb/version), [license](https://data.iana.org/time-zones/tzdb/LICENSE), [design rationale](https://data.iana.org/time-zones/tzdb/theory.html) |
| GeoNames `cities15000` | The service describes about 25,000 cities over 15,000 population plus capitals, under CC BY 4.0 with attribution. Even a trimmed, indexed projection needs a versioned snapshot, a country/region disambiguator, and a name matching policy for accents and aliases. Small places can be absent. Exact current compressed bundle size for a swkit-specific projection is **UNVERIFIED**. [Dump schema and record estimate](https://download.geonames.org/export/dump/readme.txt), [license and downloads](https://www.geonames.org/export/) |
| UN/LOCODE | Handy if the user already knows a place code such as `PL WAW`. Its scope is trade and transport locations. The list includes ports, airports and some inland places, with some blank coordinates. Coordinate resolution of one arcminute is adequate here. Coverage, duplicate human-readable labels and dataset maintenance still apply. Redistribution terms for a derived embedded index are **UNVERIFIED**. [UNECE data attributes](https://unlocode.unece.org/docs/data-attributes/), [Poland code list](https://service.unece.org/trade/locode/pl.htm) |
| Curated presets | Smallest way to support a city picker beyond coordinates. Ship a short named catalog such as major Polish cities, resolve a selected city to coordinates locally, then store the resulting pair. IANA representative points can supply a global time-zone-city picker if that scope is wanted. A site can also maintain its own small preset file if broader local coverage becomes useful. |

**Use the controller’s time zone for civil time and require coordinates for solar rules.** A city picker can be an optional form convenience that populates coordinates and displays the selection for confirmation. Persist the coordinates, so a catalog update cannot silently relocate a controller. Go’s `time.Local` can obtain rules from `TZ` or `/etc/localtime`. When it loads an anonymous `/etc/localtime` file it may expose the name `Local`, and offsets/abbreviations have many geographic matches. A named `Europe/Warsaw` zone still describes clock rules across Poland. [Go Unix time-zone source](https://go.dev/src/time/zoneinfo_unix.go), [IANA time-zone theory](https://data.iana.org/time-zones/tzdb/theory.html).

For `Europe/Warsaw`, the table gives `+5215+02100` = **52.25°N, 21.00°E**. Longitude alone shifts mean solar time by four minutes per degree, giving about 26 minutes from Warsaw to Szczecin. Latitude changes day length and shifts rise and set in opposite directions. A day-by-day 2026 calculation with the recommended equations gives the shifts below. Positive means the actual city event is later than the Warsaw preset. These are model estimates from the cited coordinates, with zero horizon dip. [IANA Warsaw entry](https://data.iana.org/time-zones/tzdb/zone1970.tab), [GeoNames Szczecin](https://www.geonames.org/3083829), [GeoNames Zgorzelec](https://www.geonames.org/search.html?country=PL&q=Polonia&startRow=300), [GeoNames Suwałki](https://www.geonames.org/757718/suwalki.html).

| City | Coordinates | Sunrise difference over 2026 | Sunset difference over 2026 |
| --- | --- | ---: | ---: |
| Szczecin | 53.42894, 14.55302 | +18.6 to +32.3 min | +19.3 to +33.0 min |
| Zgorzelec | 51.14942, 15.00835 | +18.3 to +30.2 min | +17.7 to +29.6 min |
| Suwałki | 54.11175, 22.93087 | −19.4 to +2.8 min | −18.2 to +3.9 min |

A fixed Warsaw estimate can therefore be wrong by **at least 33 minutes** within the same clock zone. An explicitly accepted approximation could suit a user who only wants a rough cue. Use coordinates as the config contract and leave the zone-based location inactive until the user selects it in the editor.

```json
{
  "Location": {
    "Latitude": 52.2297,
    "Longitude": 21.0122
  }
}
```

`Location` is optional for wall-clock-only installations. Shared validation should reject an incomplete coordinate pair and solar rules without a location. Keep the system local zone as the single clock zone for the feature. Detect or report a platform timezone change through a restart or explicit zone reload, since an existing Go `time.Location` is cached in process. [Go location initialization](https://go.dev/src/time/zoneinfo.go).

## 3. Which horizon to use

- **`sunrise` and `sunset`** use a geometric solar-center altitude of **−0.833°** (zenith 90.833°). Roughly 16 arcminutes for the apparent solar radius plus 34 arcminutes for standard horizon refraction puts the apparent upper limb at a level horizon. The calculation uses one fixed correction. [USNO definitions](https://aa.usno.navy.mil/faq/RST_defs), [NOAA equations](https://gml.noaa.gov/grad/solcalc/solareqns.PDF).
- **`dawn` and `dusk`** are worthwhile optional first-release keywords for lights and shutters. Define them as the upward and downward **−6°** crossings (civil twilight) and label them “Civil dawn” and “Civil dusk” in the editors. The same calculation supports both thresholds. For Warsaw’s representative point, the model puts June solstice dawn about 50 minutes before sunrise and dusk about 50 minutes after sunset, with about 41 minutes on the December solstice. [USNO civil twilight](https://aa.usno.navy.mil/faq/RST_defs), [Home Assistant sun and twilight triggers](https://www.home-assistant.io/integrations/sun).
- **Elevation** can wait. An open sea horizon viewed from height `z` metres has approximate geometric dip `acos(R/(R+z))` with Earth radius `R ≈ 6,371,000 m`, around 0.32° at 100 m and 1.02° at 1,000 m. In Poland that is roughly 2–3 minutes and roughly 7–10 minutes per event respectively, depending on season and latitude. This is an ideal-horizon estimate. The elevation of a house above sea level gives little information about the height of the visible horizon in a valley or behind neighboring terrain. User offsets already cover most practical adjustments. [NOAA limits on observed rise/set](https://gml.noaa.gov/grad/solcalc/calcdetails.html), [SunCalc height correction source](https://github.com/sixdouglas/suncalc/blob/master/suncalc.go).

## 4. Wall-clock scheduling in Go

### Civil time and DST

A wall-clock rule means the specified clock time in the controller’s local civil date. Calendar iteration uses civil date labels or `AddDate(0, 0, 1)` on a date representation with an unambiguous zone. Adding 24 elapsed hours can land at a different clock reading across DST. Go’s `time.Date` can select either offset at a transition and can normalize nonexistent wall times. A round-trip field check detects a gap but cannot by itself detect a fold. [Go `time.Date`, `AddDate`, `ZoneBounds`](https://pkg.go.dev/time).

For a reliable resolver, represent the requested civil fields as a UTC scalar `W`. Walk `loc.ZoneBounds()` across a surrounding UTC interval, for example `W ± 36h` for IANA zones. For each constant-offset interval with offset `o`, test the candidate `W - o`. It must be in that UTC interval and round-trip through `loc` to the exact requested fields. Treat zero bounds as unbounded, then deduplicate and sort the candidates. The same interval approach gives the solar date window by intersecting each constant-offset interval with `[civilStart - o, civilEnd - o)`. Use the next day’s date label for `civilEnd` in this calculation.

- **Gap policy:** Skip an occurrence with zero candidates. In `Europe/Warsaw`, 02:30 on 2026-03-29 has no candidate.
- **Fold policy:** Fire once at the earlier UTC candidate. In `Europe/Warsaw`, 02:30 on 2026-10-25 resolves to 00:30 UTC under CEST. The later 01:30 UTC mapping does not become a second occurrence. A local Go 1.27.4 probe checked the offsets for both Warsaw transition examples.
- **Solar offset policy:** Compute a UTC event, then add signed elapsed minutes. A solar offset can cross a local midnight or DST transition. Apply weekday filters to the solar event’s **anchor date**, even if the fire time is on the adjacent date. The editor preview should show the actual local date, time and offset.

### Clock corrections, sleep and boot

Go’s `time.Now()` has both wall and monotonic readings. Comparisons and subtraction use the monotonic reading when both operands carry it. Use a fresh `time.Now().Round(0)` for scheduler clock comparisons. Go timers take a duration and use runtime monotonic deadlines, so setting the wall clock forward does not advance an already armed timer. Go’s Linux/ARM runtime uses `CLOCK_MONOTONIC`, which omits suspend. Darwin’s runtime uses `mach_absolute_time`. Plan for the timer’s monotonic clock to pause during sleep. A capped timer will get another wall sample within roughly the cap of running time after resume, plus dispatch latency. It does not guarantee waking the machine. Actual suspend/resume timing on the target hosts is **UNVERIFIED**. [Go monotonic time and timers](https://pkg.go.dev/time#hdr-Monotonic_Clocks), [Go timer implementation](https://go.dev/src/runtime/time.go), [Go Linux/ARM clock](https://go.dev/src/runtime/sys_linux_arm.s), [Go Darwin clock](https://go.dev/src/runtime/sys_darwin.go), [Linux clock documentation](https://www.kernel.org/pub/linux/docs/man-pages/book/man-pages-6.7.pdf), [Apple clock documentation](https://developer.apple.com/documentation/kernel/1462446-mach_absolute_time).

A Pi without a working RTC may boot with a stale clock and step forward when a time source appears. With systemd-timesyncd, `After=time-set.target` can let the service start after the saved clock is restored. That target provides an approximate local clock. `systemd-time-wait-sync.service` with `time-sync.target` can wait for actual synchronization on deployments that can rely on time service availability. Keep external synchronization optional for swkit’s offline operation. Below a plausible deployment date, suppress scheduled actions while the rest of the controller starts. That guard can catch dates such as 1970 and cannot establish the accuracy of a plausible-looking clock. A battery-backed RTC provides the offline solution where boot-time accuracy is required. [systemd time targets](https://www.freedesktop.org/software/systemd/man/259/systemd.special.html), [timesyncd persisted clock](https://www.freedesktop.org/software/systemd/man/250/systemd-timesyncd.service.html), [Raspberry Pi RTC documentation](https://www.raspberrypi.com/documentation/computers/raspberry-pi.html#real-time-clock-rtc).

### Recommended loop and missed-event policy

1. Own one scheduler loop and one duration timer. Wake on cancellation, config replacement or `min(timeUntilNext, 15s)`. Re-read wall time on every wake, including timer wakes. Resolve the next occurrence from the current civil date and adjacent anchor dates as needed, using cached solar crossings per anchor date, threshold and location. In a polar stretch with no upcoming candidate in that horizon, keep the capped wake and advance the date window normally. Go’s timer-channel guarantees since Go 1.23 apply with the default Go 1.27 settings. [Go Timer](https://pkg.go.dev/time#Timer).
2. On a forward wall movement, examine occurrences in `(previousWall, now]` intersected with `[now−5m, now]`. Consider all anchor dates that can yield an instant in that window after the allowed offset. That includes prior and following anchor dates near midnight. For each scene dispatch the latest eligible occurrence in the window, breaking exact ties by config order with the later entry winning. Mark the other due entries from that wake as superseded so rewinding the clock cannot resurrect those entries. Order activations across scenes by due instant then config order. After an hour- or year-scale step, this checks a bounded recent window and discards older actions. Backward moves rebase the wall cursor and recalculate future deadlines.
3. Cold start seeds the cursor at the first plausible sample, so a reboot never replays pre-start occurrences. A step forward from a known-invalid boot clock also seeds there and starts fresh. Reload seeds new or edited rules at reload time and retains occurrence identities for unchanged rules. A clock jump during normal operation, driver delay or a late wake after suspend gets the five-minute grace. A skipped DST time or absent solar crossing has no occurrence to catch up.
4. Track an occurrence by stable rule identity and anchor date, including the selected scene and state. Retain dispatched and superseded identities across backward steps and reloads of unchanged rules for the process lifetime. Claim an occurrence before activation, log scene errors, and avoid automated retries after partial application. Scene steps can contain toggles, relative brightness or delayed actions. Exactly-once delivery across a power failure would need durable state and a delivery protocol. The proposed policy is one dispatch attempt per occurrence in a running process.
5. Dispatch explicit state activation using the existing scene code and its lifecycle. Preserve cancellation on reload/shutdown and avoid holding the provider lock over driver calls. Keep clock sampling separate from potentially blocking device I/O, with bounded pending work and the same latest-due-per-scene policy for an activation backlog. An invocation that has already entered a driver can finish under the existing scene lifecycle. [Scene implementation](/Users/hubert/go/src/swkit/scene.go:45), [provider’s explicit state activation](/Users/hubert/go/src/swkit/state_provider.go:770).

Exercise these cases with a fake wall clock before connecting drivers. Include ordinary daily recurrence, spring gap, fall fold, wall time stepped in both directions, suspend-like gaps, old boot time, solar offsets crossing both midnight boundaries, and a config reload with unchanged rules. Publish the preview and last result in the editors using local time and a zone offset where the fold would be ambiguous.

## 5. User notation and JSON

| System | Familiar precedent |
| --- | --- |
| Home Assistant | Sun trigger uses `event: sunrise` or `sunset` with optional signed offset given as `HH:MM:SS` or seconds. Automation conditions can filter weekdays. Current sun integration also exposes twilight and elevation triggers. [Sun integration](https://www.home-assistant.io/integrations/sun), [time condition](https://www.home-assistant.io/docs/scripts/conditions/#time-condition) |
| systemd | `OnCalendar=Mon..Fri *-*-* 07:30:00` uses readable weekday ranges and wall-clock times. Calendar timers support catch-up policies such as `Persistent=`. The calendar grammar covers dates and times. [Calendar grammar](https://www.freedesktop.org/software/systemd/man/latest/systemd.time.html), [timer behavior](https://www.freedesktop.org/software/systemd/man/255/systemd.timer.html) |
| Cron | `30 7 * * 1-5` is a familiar fixed-time weekday schedule. Cronie also accepts `Mon-Fri`. Cron variants have different DST behavior and their standard fields express clock and calendar values. [OpenBSD crontab format](https://man.openbsd.org/crontab.5), [Cronie crontab format](https://man7.org/linux/man-pages/man5/crontab.5.html) |
| openHAB | Astro binding exposes named events and channel offsets in minutes, with configurable earliest/latest times. Clock triggers use a cron expression. [Astro binding](https://www.openhab.org/addons/bindings/astro/), [trigger documentation](https://www.openhab.org/docs/concepts/standard-triggers) |
| Shelly Gen2+ | Official schedule RPC documents `@sunrise+30m`, `@sunset-1h30m`, and `@sunrise * * MON-FRI` for weekday filtering. Configured device latitude/longitude supplies the site. This is the closest precedent for swkit. [Shelly Schedule timespec](https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/Schedule/) |

### Compact syntax

```ebnf
schedule    = when [ " " day-selector ]       (* optional text-editor shorthand *)
when        = clock | event [ sign duration ]
clock       = HH ":" MM                      (* 00:00 through 23:59, two digits each *)
event       = "sunrise" | "sunset" | "dawn" | "dusk"
sign        = "+" | "-"
duration    = positive-integer "m"
            | positive-integer "h" [ positive-integer "m" ]
day-selector = day-item { "," day-item }
day-item    = weekday [ ".." weekday ]
weekday     = "Mon" | "Tue" | "Wed" | "Thu" | "Fri" | "Sat" | "Sun"
```

Examples are `07:30`, `sunset`, `sunrise+30m`, `sunset-1h`, and `dusk+1h15m Mon..Fri`. The range is inclusive and advances Mon through Sun. Write a selection that wraps past Sunday as `Fri..Sun,Mon`. The suffix is convenient as a display or TUI entry shorthand. Normalize parsed values and serialize weekday lists as explicit codes. Accept whole minutes up to an absolute offset of 12 hours as a proposed guardrail for daily recurrences. For a compound duration require the minute part to be 1–59. Omit the sign and offset to represent zero. An omitted weekday filter means every day. Reject duplicate normalized rules on the same state.

### Recommended persistent shape

Use a small structured schedule object with a compact string for timing. For example, this excerpt attaches a daily rule and a weekday rule to the scene state itself.

```json
{
  "Location": {
    "Latitude": 52.2297,
    "Longitude": 21.0122
  },
  "Scenes": [
    {
      "Name": "Porch",
      "Devices": ["Porch lamp"],
      "States": [
        {
          "Name": "Off",
          "Actions": ["off:Porch lamp"],
          "Schedules": [{"When": "23:00"}]
        },
        {
          "Name": "On",
          "Actions": ["on:Porch lamp"],
          "Schedules": [
            {"When": "sunset-30m", "Days": ["Mon", "Tue", "Wed", "Thu", "Fri"]}
          ]
        }
      ]
    }
  ]
}
```

Each `When` carries exactly one clock time or solar event with its offset. An optional `Days` array is easy for checkboxes and TUI multi-select to round-trip. An explicitly empty array is a validation error so that unchecking every day can be presented as deleting the rule or leaving an unsaved edit. A full discriminator object such as `{"Kind":"solar","Event":"sunset","OffsetMinutes":-30}` maps directly to editor controls but adds fields and invalid combinations for the simple hand-edited case. The recommended hybrid lets shared Go code parse and validate the short string, UI controls render the same typed value, and existing scene config without `Schedules` retain its current behavior. Thread the optional fields through the editable config and revisioned save path so a save from either editor preserves schedule data. [Existing scene state shape](/Users/hubert/go/src/swkit/scene.go:41), [editable scene shape](/Users/hubert/go/src/swkit/app/config.go:114).
