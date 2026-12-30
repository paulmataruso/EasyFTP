# CAD sample files

Kept outside `cad/` because `scripts/seed-cad-demo.mjs` uploads everything in there.

| File | Made from | How |
|---|---|---|
| `cad/A-101 Floor Plan.dwg` (AutoCAD R2000) | `cad/A-101 Floor Plan.dxf` | GNU LibreDWG 0.15 `dxf2dwg --as r2000` |
| `cad/A-101 Floor Plan.dgn` (MicroStation V7) | `cad/A-101 Floor Plan.dxf` | GDAL 3.10 `ogr2ogr -f DGN`, one level per layer: walls 1, doors 2, windows 3, furniture 4, text 5, dimensions 6 |

Both are this project's own drawing (AGPL-3.0-only); no third-party content.

There is no Revit sample: a genuine `.rvt` can only be written by Revit, and none with a
licence that allows shipping it is included. Upload one of your own to see the Revit card.
