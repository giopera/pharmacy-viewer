/* PCS (Pharmacies Completeness Status): farmacie e parafarmacie del Ministero della Salute
   confrontate con OpenStreetMap. Plain JS + MapLibre, nessun passaggio di build. */
(function () {
  "use strict";

  const { esc, HOVER, wikiKey, flash } = UI; // interfaccia comune (ui.js)

  const cfg = window.PHARMACY_VIEWER_CONFIG;
  const params = new URLSearchParams(location.search);
  const API = (params.get("api") || cfg.apiUrl).replace(/\/$/, "");

  // Ogni farmacia ha più categorie indipendenti:
  //  - tipo: farmacia o parafarmacia (forma del simbolo: cerchio o quadrato);
  //  - abbinamento: come è stata trovata la corrispondenza su OSM (colore del punto);
  //  - tag: se i tag OSM sono coerenti con i dati del Ministero (anello attorno al punto);
  //  - candidati: se c'erano altri oggetti OSM altrettanto plausibili (alone viola).
  // [chiave, colore, etichetta, descrizione]
  const KIND = [
    ["farmacia", "#475569", "Farmacie", "Vendono anche i farmaci con ricetta (dispensing=yes). Su OSM, anche quelle senza indicazioni"],
    ["parafarmacia", "#475569", "Parafarmacie", "Solo farmaci senza obbligo di ricetta (dispensing=no)"],
  ];
  const KIND_NAME = { farmacia: "Farmacia", parafarmacia: "Parafarmacia" };
  const MATCH = [
    ["ref", "#065f46", "Trovata Per Codice", "OSM riporta il codice del Ministero (ref:msal), a qualsiasi distanza"],
    ["vat", "#0d9488", "Trovata Per Partita IVA", "OSM riporta la stessa partita IVA (ref:vatin), nelle vicinanze"],
    ["near", "#16a34a", "Trovata Vicino", "Farmacia su OSM entro 75 m"],
    ["probable", "#0891b2", "Trovata Probabile", "Nome simile o stesso indirizzo entro 500 m (3 km se la posizione ufficiale è approssimativa), o senza nome su OSM entro 150 m"],
    ["msal_only", "#dc2626", "Solo Ministero", "Non trovata su OpenStreetMap"],
    ["osm_only", "#64748b", "Solo OSM", "Su OpenStreetMap, senza un codice attivo del Ministero abbinato"],
  ];
  const TAGS = [
    ["ok", "#4ade80", "Tag Coerenti", "Nessuna differenza, o solo valori equivalenti"],
    ["missing", "#f59e0b", "Tag Mancanti Su OSM", "OSM non ha alcuni tag ricavati dai dati del Ministero"],
    ["conflict", "#e11d48", "Tag In Conflitto", "Valori diversi: codice ref:msal (spesso uno vecchio), partita IVA o tipo di farmacia"],
    ["none", "#cbd5e1", "Senza Confronto", "Solo Ministero o solo OSM: niente da confrontare"],
  ];
  const AMB_COLOR = "#7c3aed";
  const AMB_DESC = "Altri oggetti OSM vicini sono candidati altrettanto plausibili";
  const COLOR = Object.fromEntries(MATCH.map(([t, c]) => [t, c]));
  const NAME = Object.fromEntries([...MATCH, ...TAGS].map(([t, , n]) => [t, n]));
  const DESC = Object.fromEntries([...MATCH, ...TAGS].map(([t, , , d]) => [t, d]));
  const TAG_COLOR = Object.fromEntries(TAGS.map(([t, c]) => [t, c]));
  // Segno bianco di ogni abbinamento, disegnato da ui.js nei punti, nella legenda e
  // nell'elenco: le categorie si distinguono anche senza vedere i colori.
  const MARK = { ref: "code", vat: "vat", near: "near", probable: "probable", msal_only: "missing", osm_only: "osm" };
  const OSM_TYPE = { n: "node", w: "way", r: "relation" };
  const PCT = new Intl.NumberFormat("it-IT", { style: "percent", maximumFractionDigits: 1 });
  const PCT0 = new Intl.NumberFormat("it-IT", { style: "percent", maximumFractionDigits: 0 });
  const DATE_FMT = new Intl.DateTimeFormat("it-IT", { dateStyle: "medium", timeStyle: "short", timeZone: "Europe/Rome" });
  const DAY_FMT = new Intl.DateTimeFormat("it-IT", { day: "numeric", month: "long", year: "numeric", timeZone: "Europe/Rome" });

  // Filtri: chiavi "k:<tipo>", "m:<abbinamento>", "t:<tag>". Una farmacia è visibile se tutte
  // le sue categorie sono attive. "a:0" manca quando si mostrano solo le ambigue.
  const ALL_KEYS = [...KIND.map(([t]) => "k:" + t), ...MATCH.map(([t]) => "m:" + t), ...TAGS.map(([t]) => "t:" + t), "a:0"];
  const saved = JSON.parse(localStorage.getItem("pv-filters") || "null");
  const enabled = new Set((saved || ALL_KEYS).filter((k) => ALL_KEYS.includes(k)));
  const passes = (k, m, t, a) => enabled.has("k:" + k) && enabled.has("m:" + m) && enabled.has("t:" + (t || "none")) && (a || enabled.has("a:0"));
  const parseCombo = (key) => { const [m, t, a, k] = key.split("|"); return [k, m, t || null, a === "1"]; };

  // ---------------------------------------------------------------- legenda
  // Clic sul nome: mostra/nasconde la categoria (simbolo sbiadito se nascosta).
  // Al passaggio del mouse: descrizione e totale in Italia.
  const legendEl = document.getElementById("legend-compare");
  const legendItems = {};
  function toggle(key, on) {
    on ? enabled.add(key) : enabled.delete(key);
    localStorage.setItem("pv-filters", JSON.stringify([...enabled]));
    render(); // i filtri lavorano sui dati già scaricati: nessuna nuova richiesta
  }
  const ACTION = ["m:msal_only", "t:missing", "t:conflict"]; // voci su cui c'è da lavorare
  function legendGroup(title, options, prefix, items, swatch) {
    const box = UI.legendGroup(title, { parent: legendEl, ...options });
    for (const [t, color, name, desc] of items) {
      const key = prefix + t;
      const btn = document.createElement("button");
      btn.className = ACTION.includes(key) ? "lg-item act" : "lg-item";
      btn.type = "button";
      btn.setAttribute("aria-pressed", String(enabled.has(key)));
      btn.innerHTML = `${swatch(t, color)}<span class="name">${name}</span><span class="lg-n"></span><span class="tip">${desc}</span>`;
      btn.addEventListener("click", () => {
        toggle(key, !enabled.has(key));
        btn.setAttribute("aria-pressed", String(enabled.has(key)));
      });
      legendItems[key] = btn;
      box.append(btn);
    }
  }
  // I totali in Italia sono accanto a ogni voce.
  const filtersActive = () => !ALL_KEYS.every((k) => enabled.has(k));
  function showAll() {
    ALL_KEYS.forEach((k) => enabled.add(k));
    Object.values(legendItems).forEach((b) => b.setAttribute("aria-pressed", "true"));
    showSwitch();
    localStorage.removeItem("pv-filters");
    updateFilteredBadge();
    render();
  }
  const updateFilteredBadge = () => UI.setFiltered(filtersActive(), showAll);
  legendEl.addEventListener("click", () => setTimeout(updateFilteredBadge));

  // Quasi tutte hanno un solo candidato: un interruttore al posto di due voci.
  const ambRow = document.createElement("button");
  ambRow.type = "button";
  ambRow.className = "lg-item lg-switch";
  ambRow.setAttribute("role", "switch");
  ambRow.innerHTML = `<span class="swatch halo"></span><span class="name">Solo Ambigue</span><span class="lg-n"></span><span class="tip">${AMB_DESC}. Negli aggregati: Anello Interno</span>`;
  const showSwitch = () => ambRow.setAttribute("aria-checked", String(!enabled.has("a:0")));
  showSwitch();
  ambRow.addEventListener("click", () => { toggle("a:0", !enabled.has("a:0")); showSwitch(); });
  updateFilteredBadge();

  legendGroup("Abbinamento", { ring: "Anello Esterno", scope: "in Italia" }, "m:", MATCH, (t, c) => UI.swatch(c, MARK[t]));
  legendGroup("Tag", { ring: "Anello Medio" }, "t:", TAGS, (t, c) => UI.ring(c, t));
  // Chiuso alla prima visita: così le altre voci stanno tutte in una finestra alta 800 px.
  legendGroup("Tipo", { open: false }, "k:", KIND, (t, c) => `<span class="swatch ${t}" style="background:${c}"></span>`);
  legendEl.append(ambRow);

  document.getElementById("dump").href = `${API}/v1/dumps/latest.osm.pbf`;

  // ---------------------------------------------------------------- mappa
  const map = UI.createMap(cfg);

  const empty = { type: "FeatureCollection", features: [] };
  // I collegamenti lunghi attraversano la città con gli estremi fuori vista: si vedono solo
  // per la farmacia aperta nei dettagli.
  const FAR_M = 500;
  let selected = "";
  const linkFilter = () => ["any", ["!", ["get", "far"]], ["==", ["get", "id"], selected]];
  function select(id) {
    selected = id;
    for (const l of ["links", "arrows"]) if (map.getLayer(l)) map.setFilter(l, linkFilter());
  }
  const colorExpr = ["match", ["get", "match_type"], ...MATCH.flatMap(([t, c]) => [t, c]), "#000"];
  const linkColor = ["case", ["get", "alt"], AMB_COLOR, colorExpr];

  // Punta di freccia: triangolo pieno, disegnato in alta risoluzione per ogni colore
  // (niente SDF, così i bordi restano nitidi). Misure in px CSS a icon-size 1 (zoom 20).
  const ARROW = { len: 14, wide: 11, ratio: 4 };
  const ARROW_MIN_PX = 32; // sotto questa lunghezza della linea la punta si nasconde
  function arrowImage(color) {
    const r = ARROW.ratio, w = ARROW.len * r, h = ARROW.wide * r, c = document.createElement("canvas");
    c.width = w; c.height = h;
    const g = c.getContext("2d");
    g.fillStyle = color;
    g.beginPath();
    g.moveTo(w, h / 2);
    g.lineTo(0, 0);
    g.lineTo(0, h);
    g.closePath();
    g.fill();
    return g.getImageData(0, 0, w, h);
  }

  // Simbolo delle parafarmacie: quadrato con il bordo del colore dello stato dei tag.
  function squareImage(match, tag) {
    const r = ARROW.ratio, n = 20 * r, compared = tag !== "none", w = (compared ? 3 : 1.5) * 1.35 * r, c = document.createElement("canvas");
    c.width = c.height = n;
    const g = c.getContext("2d");
    g.fillStyle = compared ? TAG_COLOR[tag] : "#fff";
    g.beginPath(); g.roundRect(0, 0, n, n, 4.5 * r); g.fill();
    // Come negli anelli delle farmacie: tratteggiato in conflitto, due interruzioni se manca qualcosa.
    g.fillStyle = "#fff";
    const gaps = { conflict: [3.5, 10, 16.5], missing: [10] }[tag] || [], len = tag === "missing" ? 5 : 2.6;
    for (const at of gaps) {
      g.fillRect((at - len / 2) * r, 0, len * r, n);
      if (tag === "conflict") g.fillRect(0, (at - len / 2) * r, n, len * r);
    }
    g.fillStyle = COLOR[match];
    g.beginPath(); g.roundRect(w, w, n - 2 * w, n - 2 * w, 2.5 * r); g.fill();
    return g.getImageData(0, 0, n, n);
  }

  const CLICKABLE = ["stations", "para", "osmpos"];
  // Disegnate quando servono, anche dopo un cambio della mappa di base.
  const IMAGES = {
    ...Object.fromEntries([...MATCH, ["alt", AMB_COLOR]].map(([t, color]) => ["arrow-" + t, () => arrowImage(color)])),
    ...Object.fromEntries(MATCH.flatMap(([m]) => TAGS.map(([t]) => [`para-${m}-${t}`, () => squareImage(m, t)]))),
  };
  map.on("styleimagemissing", ({ id }) => {
    if (IMAGES[id] && !map.hasImage(id)) map.addImage(id, IMAGES[id](), { pixelRatio: ARROW.ratio });
  });

  // Appena c'è lo stile, senza aspettare le tile della mappa di base.
  map.once("style.load", () => {
    for (const id of ["stations", "links", "arrows", "osmpos"]) map.addSource(id, { type: "geojson", data: empty });

    // Linea continua Ministero → OSM con la punta di freccia sull'oggetto OSM.
    map.addLayer({ id: "links", type: "line", source: "links", filter: linkFilter(),
      layout: { "line-cap": "round" },
      paint: { "line-color": linkColor, "line-width": ["interpolate", ["linear"], ["zoom"], 12, 1.5, 16, 2.5, 20, 3.5] } });
    // Tutto è calcolato dal motore della mappa a ogni fotogramma, così punta, linea e
    // nodo restano allineati anche durante lo zoom. La punta tocca il bordo del nodo OSM
    // e si nasconde quando la linea è troppo corta per contenerla.
    const zooms = [13, 14, 15, 16, 17, 18, 19, 20, 21, 22];
    map.addLayer({ id: "arrows", type: "symbol", source: "arrows", minzoom: 13, filter: linkFilter(),
      layout: { "icon-image": ["case", ["get", "alt"], "arrow-alt", ["concat", "arrow-", ["get", "match_type"]]],
                "icon-anchor": "right", "icon-rotate": ["get", "rot"],
                "icon-rotation-alignment": "map", "icon-pitch-alignment": "map",
                "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 13, 0.6, 16, 0.8, 20, 1],
                // distanza punta-centro = raggio + bordo del nodo OSM, in unità dell'icona
                "icon-offset": ["interpolate", ["linear"], ["zoom"], 13, ["literal", [-12, 0]], 16, ["literal", [-10.6, 0]], 20, ["literal", [-8.5, 0]]] },
      paint: { "icon-opacity": ["step", ["zoom"], 0,
        ...zooms.flatMap((z) => [z, ["case", [">=", ["get", "l0"], ARROW_MIN_PX / 2 ** z], 1, 0]])] } });
    // Nodo OSM di arrivo: cerchio bianco bordato del colore dell'abbinamento.
    map.addLayer({ id: "osmpos", type: "circle", source: "osmpos",
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 10, 3.5, 16, 6],
               "circle-color": "#fff", "circle-stroke-width": 2.5, "circle-stroke-color": linkColor } });
    // Alone viola per le farmacie ambigue.
    map.addLayer({ id: "halo", type: "circle", source: "stations", filter: ["==", ["get", "ambiguous"], true],
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 8, 9, 13, 12, 17, 16],
               "circle-color": "rgba(124,58,237,0.12)", "circle-stroke-width": 2, "circle-stroke-color": AMB_COLOR } });
    // Farmacia: cerchio; parafarmacia: quadrato. Colore = abbinamento, anello = stato dei tag.
    // Le posizioni approssimative (centro del paese) sono semitrasparenti.
    map.addLayer({ id: "stations", type: "circle", source: "stations", filter: ["==", ["get", "kind"], "farmacia"],
      paint: {
        "circle-radius": ["interpolate", ["linear"], ["zoom"], 8, 5, 13, 7, 17, 10],
        "circle-color": colorExpr,
        "circle-opacity": ["case", ["get", "vague"], 0.45, 1],
        "circle-stroke-width": ["match", ["get", "tag_status"], ["ok", "missing", "conflict"], 3, 1.5],
        "circle-stroke-color": ["match", ["get", "tag_status"], "ok", TAG_COLOR.ok, "missing", TAG_COLOR.missing, "conflict", TAG_COLOR.conflict, "#fff"],
      } });
    const farmacia = ["==", ["get", "kind"], "farmacia"];
    // Segni bianchi (ui.js): interruzioni dell'anello dei tag e categoria dell'abbinamento.
    const over = (id, filter, image, sizes, paint = {}) => map.addLayer({ id, type: "symbol", source: "stations", filter,
      layout: { "icon-image": image, "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 8, sizes[0], 13, sizes[1], 17, sizes[2]] }, paint });
    const mark = ["match", ["get", "match_type"], ...MATCH.flatMap(([t]) => [t, "mark-" + MARK[t]]), ""];
    const faded = { "icon-opacity": ["case", ["get", "vague"], 0.7, 1] };
    over("rings", ["all", farmacia, ["in", ["get", "tag_status"], ["literal", ["missing", "conflict"]]]],
      ["concat", "ring-", ["get", "tag_status"]], [0.5, 0.7, 1]);
    over("marks", farmacia, mark, [0.5, 0.7, 1], faded);
    map.addLayer({ id: "para", type: "symbol", source: "stations", filter: ["==", ["get", "kind"], "parafarmacia"],
      layout: { "icon-image": ["concat", "para-", ["get", "match_type"], "-", ["coalesce", ["get", "tag_status"], "none"]],
                "icon-allow-overlap": true, "icon-ignore-placement": true,
                "icon-size": ["interpolate", ["linear"], ["zoom"], 8, 0.55, 13, 0.75, 17, 1.05] },
      paint: { "icon-opacity": ["case", ["get", "vague"], 0.5, 1] } });
    over("para-marks", ["==", ["get", "kind"], "parafarmacia"], mark, [0.36, 0.5, 0.7], faded);

    for (const layer of CLICKABLE) {
      map.on("mouseenter", layer, () => (map.getCanvas().style.cursor = "pointer"));
      map.on("mouseleave", layer, () => (map.getCanvas().style.cursor = ""));
    }
    // Il nodo OSM apre lo stesso popup della farmacia collegata.
    map.on("click", (e) => {
      const f = map.queryRenderedFeatures(e.point, { layers: CLICKABLE })[0];
      if (f) openPopup(f.properties.id, UI.pointOf(f));
    });
    render();
  });

  // ---------------------------------------------------------------- dati per tile
  // La vista è divisa in tile (schema web mercator). Ogni tile viene scaricata
  // una sola volta e tenuta in cache: spostando la mappa si scaricano solo le
  // aree mancanti. Se una tile a zoom più basso contiene già tutti i punti
  // (non aggregati), viene riusata per gli zoom più alti senza nuove richieste.
  const MIN_TZ = 3, MAX_TZ = 14;
  const POINTS_FROM_TZ = 12; // sotto questo zoom si mostrano sempre aggregati
  const TILE_LIMIT = 1500;   // anche da vicino, oltre questa soglia l'API aggrega
  const GRID = 4;            // celle di aggregazione per lato di tile
  const CACHE_MAX = 600;
  const cache = new Map();  // "z/x/y" -> {clustered, features}
  const pending = new Set();
  let generation = null;

  const lon2x = (lon, z) => Math.floor(((lon + 180) / 360) * 2 ** z);
  const lat2y = (lat, z) => {
    const r = (Math.max(-85, Math.min(85, lat)) * Math.PI) / 180;
    return Math.floor(((1 - Math.log(Math.tan(r) + 1 / Math.cos(r)) / Math.PI) / 2) * 2 ** z);
  };
  const x2lon = (x, z) => (x / 2 ** z) * 360 - 180;
  const y2lat = (y, z) => (Math.atan(Math.sinh(Math.PI * (1 - (2 * y) / 2 ** z))) * 180) / Math.PI;
  const tileBbox = (z, x, y) => [x2lon(x, z), y2lat(y + 1, z), x2lon(x + 1, z), y2lat(y, z)];

  function visibleTiles() {
    const z = Math.max(MIN_TZ, Math.min(MAX_TZ, Math.floor(map.getZoom())));
    const b = map.getBounds();
    const x0 = lon2x(Math.max(-180, b.getWest()), z), x1 = lon2x(Math.min(179.999, b.getEast()), z);
    const y0 = lat2y(b.getNorth(), z), y1 = lat2y(b.getSouth(), z);
    const tiles = [];
    for (let x = x0; x <= x1; x++) for (let y = y0; y <= y1; y++) tiles.push([z, x, y]);
    return tiles;
  }

  // Tile in cache per questa posizione: la tile stessa o un antenato con tutti i punti.
  function cached(z, x, y) {
    const own = cache.get(`${z}/${x}/${y}`);
    if (own) return own;
    for (let dz = 1; z - dz >= MIN_TZ; dz++) {
      const anc = cache.get(`${z - dz}/${x >> dz}/${y >> dz}`);
      if (anc && !anc.clustered) return anc;
    }
    return null;
  }

  function remember(key, value) {
    cache.delete(key);
    cache.set(key, value);
    while (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value);
  }

  async function fetchTile(z, x, y) {
    const key = `${z}/${x}/${y}`;
    if (pending.has(key)) return;
    pending.add(key);
    try {
      const q = new URLSearchParams({ bbox: tileBbox(z, x, y).map((v) => v.toFixed(6)).join(","),
                                      limit: String(z >= POINTS_FROM_TZ ? TILE_LIMIT : 1), grid: String(GRID) });
      const fc = await UI.getJSON(`${API}/v1/stations?${q}`);
      if (generation !== null && fc.generation !== generation) cache.clear(); // nuovi dati sul server
      generation = fc.generation;
      remember(key, { clustered: !!fc.clustered, features: fc.features });
      failed = null;
    } catch (err) {
      console.error(key, err);
      failed = err;
    } finally {
      pending.delete(key);
    }
  }

  let loads = 0, failed = null;
  // Una mappa vuota sembra senza farmacie: se il server non risponde lo dice, con "Riprova".
  let warned = false;
  function showFailure() {
    if (!failed && !warned) return;
    warned = !!failed;
    UI.dataError(failed, () => { loadStatus(); loadStats(); update(); });
  }
  async function update() {
    const tiles = visibleTiles();
    const missing = tiles.filter(([z, x, y]) => !cached(z, x, y));
    render();
    if (!missing.length) return;
    const loading = document.getElementById("loading");
    loading.hidden = false;
    loads++;
    // Al massimo 6 richieste in parallelo.
    const queue = missing.slice();
    await Promise.all(Array.from({ length: Math.min(6, queue.length) }, async () => {
      while (queue.length) {
        await fetchTile(...queue.shift());
        render();
      }
    }));
    if (--loads === 0) { loading.hidden = true; showFailure(); }
  }

  // ---------------------------------------------------------------- disegno
  const markers = new Map(); // chiave aggregato -> marker HTML
  let hoverPopup = null;

  // Direzione (gradi da nord, in senso orario) da a verso b, in proiezione mercatore.
  function bearing(a, b) {
    const pa = maplibregl.MercatorCoordinate.fromLngLat(a), pb = maplibregl.MercatorCoordinate.fromLngLat(b);
    return (Math.atan2(pb.x - pa.x, -(pb.y - pa.y)) * 180) / Math.PI;
  }

  function addLink(out, id, mtype, from, to, alt) {
    const far = new maplibregl.LngLat(...from).distanceTo(new maplibregl.LngLat(...to)) > FAR_M;
    const props = { id, match_type: mtype, alt, far };
    out.links.push({ type: "Feature", properties: props, geometry: { type: "LineString", coordinates: [from, to] } });
    out.osmpos.push(UI.withPoint({ type: "Feature", properties: props, geometry: { type: "Point", coordinates: to } }));
    // l0: lunghezza della linea in pixel a zoom 0 (mondo di 512 px), per nascondere la punta se non ci sta.
    const pa = maplibregl.MercatorCoordinate.fromLngLat(from), pb = maplibregl.MercatorCoordinate.fromLngLat(to);
    const l0 = Math.hypot(pb.x - pa.x, pb.y - pa.y) * 512;
    out.arrows.push({ type: "Feature", properties: { ...props, rot: bearing(from, to) - 90, l0 },
      geometry: { type: "Point", coordinates: to } });
  }

  function render() {
    const seen = new Set();
    const points = [], out = { links: [], arrows: [], osmpos: [] };
    const clusters = [];
    const used = new Set();
    for (const [z, x, y] of visibleTiles()) {
      const t = cached(z, x, y);
      if (!t || used.has(t)) continue;
      used.add(t);
      if (t.clustered) {
        t.features.forEach((f, i) => clusters.push([`${z}/${x}/${y}/${i}`, f]));
        continue;
      }
      for (const f of t.features) {
        const p = f.properties;
        if (seen.has(p.id) || !passes(p.kind, p.match_type, p.tag_status, p.ambiguous)) continue;
        seen.add(p.id);
        // Sbiadita solo se è disegnata nella posizione approssimativa (non su quella di OSM).
        points.push(UI.withPoint({ ...f, properties: { ...p, vague: p.approx && !p.osm } }));
        if (!p.msal || p.msal.lon == null || p.approx) continue;
        const from = [p.msal.lon, p.msal.lat];
        if (p.osm) addLink(out, p.id, p.match_type, from, [p.osm.lon, p.osm.lat], false);
        // Farmacia ambigua: una freccia verso ogni altro candidato OSM.
        if (p.ambiguous) for (const c of p.candidates || []) addLink(out, p.id, p.match_type, from, [c.lon, c.lat], true);
      }
    }
    renderClusters(clusters); // non hanno bisogno della mappa di base
    inView = { points, clustered: clusters.length > 0 };
    if (points.length || markers.size) UI.drawn();
    UI.refreshObjects();
    if (!map.getSource("stations")) return;
    map.getSource("stations").setData({ type: "FeatureCollection", features: points });
    for (const k of ["links", "arrows", "osmpos"]) map.getSource(k).setData({ type: "FeatureCollection", features: out[k] });
  }

  // Elenco delle farmacie nella vista, per chi usa la tastiera o un lettore di schermo.
  let inView = { points: [], clustered: false };
  function listRows() {
    const b = map.getBounds(), rows = [];
    for (const { properties: p } of inView.points) {
      if (!b.contains([p.lon, p.lat])) continue;
      const tags = p.tag_status === "missing" || p.tag_status === "conflict" ? NAME[p.tag_status] : null;
      rows.push({ id: p.id, title: p.osm?.name || p.msal?.name || KIND_NAME[p.kind], at: [p.lon, p.lat], color: COLOR[p.match_type], mark: MARK[p.match_type],
        sub: [p.kind === "parafarmacia" ? KIND_NAME[p.kind] : null, NAME[p.match_type], tags, p.ambiguous ? "Ambigua" : null].filter(Boolean).join(" · ") });
    }
    return rows.length || !inView.clustered ? rows : "Avvicinati per vedere le singole farmacie";
  }
  UI.setObjects({ title: "Farmacie nella vista", rows: listRows, open: (row) => openPopup(row.id, row.at) });

  const MIN_SPACING = 110; // distanza minima in px tra i centri di due aggregati
  const pieRadius = (total) => Math.round(21 + 7 * Math.log10(total + 1));

  // Unisce gli aggregati che sullo schermo si sovrapporrebbero, così la mappa
  // resta leggibile a qualsiasi zoom (anche tra tile diverse).
  function mergeOnScreen(clusters) {
    const items = [];
    for (const [, f] of clusters) {
      const counts = {}, tags = {};
      let total = 0, amb = 0, para = 0;
      for (const [key, n] of Object.entries(f.properties.counts)) {
        const [k, m, t, a] = parseCombo(key);
        if (!n || !passes(k, m, t, a)) continue;
        counts[m] = (counts[m] || 0) + n;
        tags[t || "none"] = (tags[t || "none"] || 0) + n;
        if (a) amb += n;
        if (k === "parafarmacia") para += n;
        total += n;
      }
      if (!total) continue;
      const [lon, lat] = f.geometry.coordinates;
      const pt = map.project([lon, lat]);
      items.push({ lon, lat, x: pt.x, y: pt.y, counts, tags, amb, para, total });
    }
    items.sort((a, b) => b.total - a.total);
    const kept = [];
    for (const it of items) {
      const host = kept.find((k) => Math.hypot(k.x - it.x, k.y - it.y) <
        Math.max(MIN_SPACING, pieRadius(k.total) + pieRadius(it.total) + 12));
      if (!host) { kept.push(it); continue; }
      const w = host.total + it.total;
      host.lon = (host.lon * host.total + it.lon * it.total) / w;
      host.lat = (host.lat * host.total + it.lat * it.total) / w;
      host.x = (host.x * host.total + it.x * it.total) / w;
      host.y = (host.y * host.total + it.y * it.total) / w;
      for (const [t, n] of Object.entries(it.counts)) host.counts[t] = (host.counts[t] || 0) + n;
      for (const [t, n] of Object.entries(it.tags)) host.tags[t] = (host.tags[t] || 0) + n;
      host.amb += it.amb;
      host.para += it.para;
      host.total = w;
    }
    return kept;
  }

  function renderClusters(clusters) {
    const keep = new Set();
    for (const c of mergeOnScreen(clusters)) {
      const counts = MATCH.map(([t]) => [t, c.counts[t] || 0]).filter(([, n]) => n > 0);
      const total = c.total, center = [c.lon, c.lat];
      const sig = `${c.lon.toFixed(5)},${c.lat.toFixed(5)}|${counts.map(([t, n]) => t + n).join(",")}|` +
        `${Object.entries(c.tags).map(([t, n]) => t + n).join(",")}|${c.amb}|${c.para}`;
      keep.add(sig);
      if (markers.has(sig)) continue;
      const el = pieElement(counts, c.tags, c.amb, total);
      const [top, topN] = counts.reduce((a, b) => (b[1] > a[1] ? b : a));
      const label = `${UI.num(total)} tra farmacie e parafarmacie, ${PCT0.format(topN / total)} ${NAME[top]}. Ingrandisci`;
      const hide = () => { hoverPopup?.remove(); hoverPopup = null; };
      const details = () => {
        hide();
        hoverPopup = new maplibregl.Popup({ closeButton: false, offset: el.offsetWidth / 2 + 4, className: "pie-popup", focusAfterOpen: false })
          .setLngLat(center).setHTML(pieDetails(counts, c.tags, c.amb, c.para, total)).addTo(map);
      };
      el.addEventListener("click", (e) => {
        e.stopPropagation();
        hide();
        map.getCanvas().focus({ preventScroll: true }); // l'aggregato sparisce: si continua dalla mappa
        map.easeTo({ center, zoom: Math.min(map.getZoom() + 2, 16) });
      });
      // Al tocco: solo ingrandimento.
      el.addEventListener("pointerenter", (e) => { if (e.pointerType === "mouse" && HOVER.matches) details(); });
      el.addEventListener("pointerleave", hide);
      el.addEventListener("focus", () => { if (el.matches(":focus-visible")) details(); });
      el.addEventListener("blur", hide);
      markers.set(sig, new maplibregl.Marker({ element: el }).setLngLat(center).addTo(map));
      el.setAttribute("aria-label", label); // dopo addTo, che scrive "Map marker"
    }
    for (const [sig, m] of markers) {
      if (!keep.has(sig)) { m.remove(); markers.delete(sig); }
    }
  }

  // Grafico ad anelli concentrici con il totale al centro:
  //  esterno = abbinamento, centrale = stato dei tag, interno = farmacie ambigue.
  const PIE_TAG_COLOR = { ...TAG_COLOR, none: "var(--line)" };
  function ring(r, outer, inner, parts, total) {
    let angle = -Math.PI / 2, out = "";
    const p = (rad, a) => `${(r + rad * Math.cos(a)).toFixed(2)} ${(r + rad * Math.sin(a)).toFixed(2)}`;
    for (const [color, n] of parts) {
      const frac = n / total;
      if (frac <= 0) continue;
      if (frac >= 0.9999) {
        out += `<circle cx="${r}" cy="${r}" r="${(outer + inner) / 2}" fill="none" stroke="${color}" stroke-width="${outer - inner}"/>`;
        break;
      }
      const a1 = angle + frac * 2 * Math.PI, large = frac > 0.5 ? 1 : 0;
      out += `<path d="M ${p(outer, angle)} A ${outer} ${outer} 0 ${large} 1 ${p(outer, a1)} L ${p(inner, a1)} A ${inner} ${inner} 0 ${large} 0 ${p(inner, angle)} Z" fill="${color}"/>`;
      angle = a1;
    }
    return out;
  }

  function pieElement(counts, tags, amb, total) {
    const r = pieRadius(total); // raggio in px
    const r1 = r * 0.74, r2 = r * 0.56, r3 = r * 0.47; // limiti degli anelli
    const tagParts = TAGS.map(([t]) => [PIE_TAG_COLOR[t], tags[t] || 0]);
    const paths = ring(r, r, r1 + 1, counts.map(([t, n]) => [COLOR[t], n]), total)
      + ring(r, r1, r2 + 1, tagParts, total)
      + `<circle cx="${r}" cy="${r}" r="${(r2 + r3) / 2}" class="track" stroke-width="${r2 - r3}"/>`
      + ring(r, r2, r3, [[AMB_COLOR, amb]], total);
    const size = r * 2;
    const el = document.createElement("button");
    el.type = "button";
    el.className = "pie";
    el.innerHTML = `<svg aria-hidden="true" width="${size}" height="${size}" viewBox="0 0 ${size} ${size}">
      <circle cx="${r}" cy="${r}" r="${r}" class="bg"/>${paths}
      <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central" font-size="${Math.max(10, Math.round(r3 * 0.68))}">${UI.num(total)}</text></svg>`;
    return el;
  }

  function pieDetails(counts, tags, amb, para, total) {
    const row = (sw, name, n) => `<tr><td>${sw}${name}</td><td class="n">${PCT.format(n / total)}</td><td class="n">${UI.num(n)}</td></tr>`;
    const m = counts.slice().sort((a, b) => b[1] - a[1]).map(([t, n]) => row(UI.swatch(COLOR[t], MARK[t]), NAME[t], n)).join("");
    const t = TAGS.filter(([k]) => tags[k]).map(([k]) => row(UI.ring(TAG_COLOR[k], k), NAME[k], tags[k])).join("");
    const a = amb ? row(`<span class="sw halo"></span>`, "Ambigua", amb) : "";
    const part = (name, rows) => (rows ? `<tr class="ring-name"><td colspan="3">Anello ${name}</td></tr>${rows}` : "");
    return `<div class="pie-details"><b>${UI.num(total - para)} farmacie, ${UI.num(para)} parafarmacie</b>
      <table>${part("Esterno", m)}${part("Medio", t)}${part("Interno", a)}</table>
      <div class="hint">Clic per ingrandire</div></div>`;
  }

  // ---------------------------------------------------------------- popup stazione
  // Indirizzo del Ministero normalizzato (via con DUG, numero civico), o il testo originale.
  function address(t) {
    const street = t["addr:street"];
    if (!street) return t["addr:street_address"] || "";
    return t["addr:housenumber"] ? `${street}, ${t["addr:housenumber"]}` : street;
  }
  // ---------------------------------------------------------------- editor
  // Tag proposti per OSM a partire dai dati del Ministero, con il codice ref:msal, che
  // permette al prossimo confronto di abbinare la farmacia "per codice". Niente nome:
  // quello del Ministero è spesso la società o una persona, non l'insegna.
  const PROPOSED = ["amenity", "healthcare", "dispensing", "ref:msal", "ref:vatin"];
  const proposedTags = (t) => Object.fromEntries(PROPOSED.filter((k) => t[k]).map((k) => [k, String(t[k])]));
  const CHANGESET = {
    comment: "Farmacie e parafarmacie: dati del Ministero della Salute tramite PCS",
    source: "Ministero della Salute (open data farmacie e parafarmacie)",
    hashtags: "#PCS",
  };
  const tagText = (tags) => Object.entries(tags).map(([k, v]) => `${k}=${v}`).join("\n");
  const josmTagParam = (tags) => encodeURIComponent(Object.entries(tags).map(([k, v]) => `${k}=${v}`).join("|"));
  const idHash = (extra) => new URLSearchParams({ ...extra, ...CHANGESET }).toString().replace(/\+/g, "%20");
  const JOSM = "http://127.0.0.1:8111";

  // JOSM: scarica l'area (con commento e fonte del changeset), poi esegue il comando.
  async function josm(lat, lon, then) {
    const d = 0.0008;
    const f = (v) => (+v).toFixed(6);
    const q = new URLSearchParams({ left: f(lon - d), right: f(+lon + d), bottom: f(lat - d), top: f(+lat + d),
      changeset_comment: CHANGESET.comment, changeset_source: CHANGESET.source, changeset_hashtags: CHANGESET.hashtags });
    try {
      await fetch(`${JOSM}/load_and_zoom?${q}${then.select ? `&select=${then.select}` : ""}${then.addtags ? `&addtags=${then.addtags}` : ""}`, { mode: "no-cors" });
      if (then.addNode) await fetch(`${JOSM}/add_node?lon=${lon}&lat=${lat}&addtags=${then.addNode}`, { mode: "no-cors" });
      return true;
    } catch (err) {
      return false;
    }
  }

  // Pulsanti nel popup/pannello (delegati: il contenuto viene ricreato a ogni apertura).
  document.addEventListener("click", async (e) => {
    const b = e.target.closest("[data-josm],[data-copy]");
    if (!b) return;
    e.preventDefault();
    if (b.dataset.copy != null) {
      // Prima copia (la pagina deve avere il focus), poi apri iD in una nuova scheda.
      let ok = true;
      try { await navigator.clipboard.writeText(b.dataset.copy); } catch (err) { ok = false; }
      if (b.dataset.open) {
        const win = window.open(b.dataset.open, "_blank");
        if (win) win.opener = null; else location.href = b.dataset.open;
      }
      flash(b, ok ? (b.dataset.open ? "Tag copiati: incollali in iD ✓" : "Copiati ✓") : "Copia dei tag non riuscita");
      return;
    }
    const o = JSON.parse(b.dataset.josm);
    flash(b, (await josm(o.lat, o.lon, o)) ? "Inviato a JOSM ✓" : "JOSM non risponde (controllo remoto attivo?)");
  });

  // ---------------------------------------------------------------- confronto tag
  // Lo stato di ogni tag arriva dal server (stesse regole usate per le categorie):
  // in conflitto, mancante su OSM, equivalente, uguale.
  const STATES = {
    conflict: { icon: "≠", label: "In conflitto", many: "in conflitto", order: 0 },
    missing: { icon: "+", label: "Manca su OSM", many: "mancano su OSM", order: 1 },
    equiv: { icon: "≈", label: "Equivalente", many: "equivalenti", order: 4 },
    same: { icon: "✓", label: "Uguale", many: "uguali", order: 5 },
    osm: { icon: "·", label: "Solo su OSM", order: 6 },
    msal: { icon: "·", label: "Solo nei dati del Ministero", order: 7 },
    info: { icon: "·", label: "Non confrontato (il nome del Ministero è spesso la società, non l'insegna)", order: 8 },
  };

  // Valori lunghi: a capo dopo i separatori invece che a metà parola.
  const breakable = (v) => esc(v).replace(/[_/;:@.](?=[^\s;])/g, "$&<wbr>");

  const NOT_COMPARED = new Set(["name"]);
  function diffTable(ptags, otags, serverDiff, hasMin, hasOsm) {
    const keys = [...new Set([...Object.keys(ptags), ...Object.keys(otags)])];
    if (!keys.length) return "";
    const rows = keys.map((k) => {
      const pv = ptags[k], ov = otags[k], d = serverDiff[k];
      let st;
      if (!hasOsm) st = "msal";
      else if (d) st = { diff: "conflict" }[d[2]] || d[2] || "conflict"; // [ministero, osm, stato]
      else if (NOT_COMPARED.has(k) && pv != null) st = "info";
      else if (pv == null) st = "osm";
      else if (ov == null) st = "msal";
      else st = String(pv).trim() === String(ov).trim() ? "same" : "equiv";
      return { k, st: STATES[st] ? st : "conflict", pv, ov };
    }).sort((a, b) => STATES[a.st].order - STATES[b.st].order || a.k.localeCompare(b.k));
    const counts = {};
    rows.forEach((r) => (counts[r.st] = (counts[r.st] || 0) + 1));
    const summary = hasMin && hasOsm ? ["conflict", "missing", "equiv", "same"].filter((s) => counts[s])
      .map((s) => `<span class="chip ${s}">${STATES[s].icon} ${counts[s]} ${counts[s] === 1 ? STATES[s].label.toLowerCase().replace("osm", "OSM") : STATES[s].many}</span>`).join("") : "";
    const none = '<span class="none">—</span>';
    const both = hasMin && hasOsm; // con una fonte sola non c'è nulla da confrontare
    const body = rows.map((r) => `<tr class="${r.st}" title="${STATES[r.st].label}">
        <th>${wikiKey(r.k, r.ov ?? r.pv)}</th>
        ${hasMin ? `<td>${r.pv == null ? none : breakable(r.pv)}</td>` : ""}
        ${hasOsm ? `<td>${r.ov == null ? none : breakable(r.ov)}</td>` : ""}
        ${both ? `<td class="st"><span aria-hidden="true">${STATES[r.st].icon}</span><span class="sr-only">${STATES[r.st].label}</span></td>` : ""}</tr>`).join("");
    return `${summary ? `<div class="chips">${summary}</div>` : ""}
      <table class="diff-table"><tr><th>Tag</th>${hasMin ? "<th>Ministero</th>" : ""}${hasOsm ? "<th>OSM</th>" : ""}${both ? '<th class="st">Stato</th>' : ""}</tr>${body}</table>`;
  }

  function badges(d) {
    const out = [UI.badge(NAME[d.match_type], COLOR[d.match_type], DESC[d.match_type])];
    if (d.tag_status) out.push(UI.badge(NAME[d.tag_status], d.tag_status === "ok" ? COLOR.near : TAG_COLOR[d.tag_status], DESC[d.tag_status]));
    if (d.ambiguous) out.push(UI.badge("Ambigua", AMB_COLOR, AMB_DESC));
    return out.join(" ");
  }

  const station = (id) => UI.getJSON(`${API}/v1/stations/${encodeURIComponent(id)}`);
  // Nell'indirizzo: ?r=n123 per gli oggetti solo su OSM, ?r=msal:2756 per il Ministero.
  const toLink = (id) => id.replace(/^osm:/, "");
  const fromLink = (r) => (/^[nwr]\d+$/.test(r) ? "osm:" + r : r);
  async function openLinked(r) {
    try {
      const f = await station(fromLink(r));
      const at = f.geometry.coordinates;
      map.jumpTo({ center: at, zoom: Math.max(map.getZoom(), 16) });
      openPopup(f.properties.id, at);
    } catch (err) {
      if (err.status === 404) UI.notice("La farmacia del collegamento non c'è più", "Chiudi", () => UI.notice());
      else UI.dataError(err, () => openLinked(r));
    }
  }

  async function openPopup(id, lngLat) {
    const popup = UI.openDetails(lngLat, () => select(""), toLink(id));
    select(id);
    let data;
    try {
      data = (await station(id)).properties;
    } catch (err) {
      popup.setHTML(`Impossibile caricare i dettagli: ${esc(err.message)}`);
      return;
    }
    const mim = data.msal, osm = data.osm, diff = data.diff || {};
    const all = mim ? mim.tags : {}, otags = osm?.tags || {};
    // Solo i tag OSM: niente chiavi interne (@...) né l'indirizzo originale.
    const ptags = Object.fromEntries(Object.entries(all).filter(([k]) => !k.startsWith("@") && k !== "addr:street_address"));
    const table = diffTable(ptags, otags, diff, !!mim, !!osm);
    // Posizione della Regione Lombardia (CC BY 4.0): serve a trovare la farmacia, non va copiata su OSM.
    const regional = mim?.position_source === "lombardia";
    // Senza una posizione ufficiale precisa si usa quella di OSM.
    const [lon, lat] = mim && !(data.approx && osm) ? [mim.lon, mim.lat] : [osm.lon, osm.lat];
    const links = [], editors = [];
    const attr = (o) => esc(JSON.stringify(o));
    if (osm) {
      const t = OSM_TYPE[osm.type];
      // Solo i tag che mancano su OSM: i valori in conflitto vanno controllati a mano.
      // Se il tipo è diverso (farmacia o parafarmacia) i codici potrebbero essere di un altro esercizio.
      const otherKind = diff.dispensing?.[2] === "conflict";
      const missing = otherKind ? {} : Object.fromEntries(Object.entries(diff)
        .filter(([, d]) => d[2] === "missing" && String(d[0]).length <= 255).map(([k, d]) => [k, String(d[0])]));
      const n = Object.keys(missing).length;
      links.push(`<a href="${osm.url}" target="_blank" rel="noopener">OSM ${t}/${osm.id}</a>`);
      const idUrl = `https://www.openstreetmap.org/edit?editor=id&${t}=${osm.id}#${idHash({})}`;
      const add = `aggiungi ${n} tag ${n === 1 ? "mancante" : "mancanti"}`;
      // Colorato solo se c'è qualcosa da sistemare.
      const todo = n || (mim ? data.tag_status !== "ok" : data.note);
      editors.push(n
        ? `<button type="button" class="ed primary" data-open="${esc(idUrl)}" data-copy="${esc(tagText(missing))}" title="Apre iD e copia i tag mancanti, da incollare nella vista testo dei tag">iD: ${add}</button>`
        : `<a class="ed${todo ? " primary" : ""}" href="${esc(idUrl)}" target="_blank" rel="noopener">Modifica in iD</a>`);
      editors.push(`<button type="button" class="ed" data-josm="${attr({ lat: osm.lat, lon: osm.lon, select: `${t}${osm.id}`,
        addtags: n ? josmTagParam(missing) : "" })}">${n ? `JOSM: ${add}` : "Apri in JOSM"}</button>`);
    } else if (mim) {
      const tags = proposedTags(all);
      // Con una posizione approssimativa il punto va cercato a mano: solo i tag, da incollare.
      if (data.approx) editors.push(`<button type="button" class="ed primary" data-copy="${esc(tagText(tags))}">Copia i tag</button>`);
      else {
        editors.push(`<button type="button" class="ed primary" data-open="${esc(`https://www.openstreetmap.org/edit?editor=id#${idHash({ map: `20/${lat}/${lon}` })}`)}"
          data-copy="${esc(tagText(tags))}" title="Apre iD sul punto e copia i tag: ${regional ? "metti il punto dove vedi la farmacia" : "aggiungi un punto"} e incollali nella vista testo dei tag">Aggiungi in iD con tutti i tag</button>`);
        editors.push(regional ? `<button type="button" class="ed" data-josm="${attr({ lat, lon })}">Apri la zona in JOSM</button>`
          : `<button type="button" class="ed" data-josm="${attr({ lat, lon, addNode: josmTagParam(tags) })}">Aggiungi in JOSM con tutti i tag</button>`);
      }
    } else {
      links.push(`<a href="https://www.openstreetmap.org/edit?editor=id#map=20/${lat}/${lon}" target="_blank" rel="noopener">Modifica in iD</a>`);
    }
    const cands = (data.candidates || []).map((c) =>
      `<li><a href="https://www.openstreetmap.org/${OSM_TYPE[c.osm_type]}/${c.osm_id}" target="_blank" rel="noopener">${OSM_TYPE[c.osm_type]}/${c.osm_id}</a>
       · ${UI.num(c.distance_m)} m${c.name ? ` · ${esc(c.name)}` : ""}${c.taken ? " · già abbinato a un'altra farmacia" : ""}</li>`).join("");
    const candTitle = data.ambiguous ? "Altri candidati OSM altrettanto plausibili" : "Oggetti OSM più vicini";
    const title = otags.name || all.name || KIND_NAME[data.kind];
    const sub = [KIND_NAME[data.kind], all["@tipologia"] && all["@tipologia"] !== "Ordinaria" ? all["@tipologia"] : null].filter(Boolean).join(" · ");
    const where = mim ? [address(all), all["@frazione"], [all["addr:postcode"], all["addr:city"], all["addr:province"] && `(${all["addr:province"]})`].filter(Boolean).join(" ")].filter(Boolean).join(", ") : "";
    popup.setHTML(`<div class="popup">
      <h2>${esc(title)} <span class="h-sub">${esc(sub)}</span></h2>
      ${where ? `<div class="addr">${esc(where)}</div>` : ""}
      ${all.name && otags.name ? `<div class="muted">Nome nei dati del Ministero: ${esc(all.name)}</div>` : ""}
      ${all["@inizio_validita"] ? `<div class="muted">Autorizzazione valida dal ${fmtDay(all["@inizio_validita"])}</div>` : ""}
      <div class="badges">${badges(data)}</div>
      <div>${DESC[data.match_type]}${data.distance_m != null ? ` · <b>${UI.num(data.distance_m)} m</b> di distanza` : ""}</div>
      ${noteHTML(data.note)}
      ${diff.dispensing?.[2] === "conflict" ? `<div class="warn">Per il Ministero è una ${KIND_NAME[data.kind].toLowerCase()}, su OSM no: controlla che siano lo stesso esercizio prima di aggiungere i codici.</div>` : ""}
      ${data.approx ? `<div class="warn">${osm ? `${regional ? "La Regione Lombardia" : "Il Ministero"} non ha una posizione precisa: sulla mappa è mostrata quella di OSM.`
        : `Posizione approssimativa: ${regional ? "la Regione Lombardia" : "il Ministero"} ha messo più farmacie nello stesso punto. Cerca l'indirizzo prima di aggiungerla.`}</div>` : ""}
      ${data.match_type === "msal_only" && !data.approx ? `<div class="muted">${regional
        ? "Posizione della Regione Lombardia: usala per trovare la farmacia, poi metti il punto dalle immagini aeree o sul posto, senza copiare le coordinate."
        : "Controlla l'indirizzo prima di aggiungerla: le posizioni del Ministero non sono verificate."}</div>` : regional && !data.approx ? `<div class="muted">Posizione ufficiale della Regione Lombardia, più precisa di quella del Ministero.</div>` : ""}
      <div class="links">${links.join("")}</div>
      ${editors.length ? `<div class="editors">${editors.join("")}</div>` : ""}
      ${table}
      ${cands ? `<div class="cands"><b>${candTitle}</b><ul>${cands}</ul></div>` : ""}
    </div>`);
  }
  // Perché una farmacia è solo su OSM, quando lo dice il suo codice.
  function noteHTML(n) {
    if (!n) return "";
    if (n.why === "closed") return `<div class="warn">Il codice ${esc(n.ref)} non è più attivo${n.on ? ` dal ${fmtDay(n.on)}` : ""}: la farmacia può essere chiusa o avere un codice nuovo.</div>`;
    return `<div class="warn">Il codice ${esc(n.ref)} è anche su <a href="https://www.openstreetmap.org/${OSM_TYPE[n.osm_type]}/${n.osm_id}" target="_blank" rel="noopener">un altro oggetto OSM</a>, abbinato al suo posto.</div>`;
  }

  // ---------------------------------------------------------------- stato e totali
  const fmtDate = (s) => (s ? DATE_FMT.format(new Date(s)) : "sconosciuto");
  const fmtDay = (d) => DAY_FMT.format(new Date(d + "T12:00:00Z"));
  // Quota dell'elenco del Ministero trovata su OSM, comprese le farmacie senza posizione
  // (non sono sulla mappa, ma si sa che su OSM non sono state trovate).
  function showCompleteness(c) {
    if (!c?.msal_total) return;
    const found = MATCH.reduce((n, [t]) => n + (/_only$/.test(t) ? 0 : c.counts?.[t] || 0), 0);
    UI.setCompleteness(found, c.msal_total, "farmacie e parafarmacie su OSM");
  }
  async function loadStatus() {
    try {
      const s = await (await fetch(`${API}/v1/status`)).json();
      const lagMin = s.osm?.data_timestamp ? (Date.now() - new Date(s.osm.data_timestamp)) / 60000 : Infinity;
      const errors = Object.keys(s.errors || {});
      let state, text;
      if (errors.length) { state = "bad"; text = "Problema di aggiornamento: " + errors.join(", "); }
      else if (s.osm?.feed_status && s.osm.feed_status !== "ready") { state = "updating"; text = "Importazione dei dati OSM in corso"; }
      else if (!s.conflation || (s.pending_rebuild && lagMin > 30)) { state = "updating"; text = "Aggiornamento dei dati OSM in corso"; }
      else { state = "ok"; text = "Dati aggiornati"; }
      showCompleteness(s.conflation);
      const ext = [...new Set(Object.values(s.msal?.extraction || {}).filter(Boolean))].map(fmtDay).join(" e ");
      const c = s.conflation || {}, unplaced = Object.values(c.unplaced || {}).reduce((a, b) => a + b, 0);
      UI.setStatus(state, text, `<div>Dati del Ministero del: ${esc(ext || "non caricati")}${s.msal?.source === "alltheplaces" ? " (tramite All The Places)" : ""}${s.msal?.counts
        ? ` · ${UI.num(s.msal.counts.farmacia)} farmacie, ${UI.num(s.msal.counts.parafarmacia)} parafarmacie` : ""}</div>
        ${s.lombardia?.updated && c.lombardia?.positions ? `<div>Posizioni della Regione Lombardia del: ${esc(fmtDay(s.lombardia.updated))} · ${UI.num(c.lombardia.positions)} farmacie</div>` : ""}
        ${unplaced ? `<div><a href="${esc(API)}/v1/unplaced" target="_blank" rel="noopener">${UI.num(unplaced)} senza posizione</a>, non trovate su OSM: non sono sulla mappa</div>` : ""}
        <div>Dati OSM aggiornati al: ${fmtDate(s.osm?.data_timestamp)}</div>
        <div>Confronto aggiornato ai dati OSM del: ${fmtDate(s.current_as_of || s.conflation?.built_at)}</div>
        <div>Ultimo ricalcolo: ${fmtDate(s.conflation?.built_at)}</div>
        ${s.warnings?.length ? `<div>${esc(s.warnings.map((w) => w.message).join("; "))}</div>` : ""}`);
    } catch (err) {
      UI.setStatus("bad", "API non raggiungibile", `<div>${esc(API)}</div>`);
    }
  }

  async function loadStats() {
    try {
      const s = await (await fetch(`${API}/v1/stats`)).json();
      const set = (key, n) => {
        if (legendItems[key]) legendItems[key].querySelector(".lg-n").textContent = UI.num(n || 0);
      };
      for (const [t] of MATCH) set("m:" + t, s.counts[t]);
      for (const [k] of KIND) set("k:" + k, s.kind_counts?.[k]);
      if (s.tag_counts) {
        const tc = s.tag_counts;
        for (const [t] of TAGS) set("t:" + t, t === "none" ? (s.counts.msal_only || 0) + (s.counts.osm_only || 0) : tc[t]);
        ambRow.querySelector(".lg-n").textContent = UI.num(s.ambiguous || 0);
      }
    } catch (err) { /* i totali sono facoltativi */ }
  }

  map.on("moveend", update);
  update();
  if (UI.linkedId) openLinked(UI.linkedId);
  loadStatus();
  loadStats();
  setInterval(() => { loadStatus(); loadStats(); }, 5 * 60 * 1000);
})();
