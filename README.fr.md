[English](README.md) | Français

# PlaceSonar — Autocomplétion d'adresses (service Go + Photon + Redis)

**L'autocomplétion d'adresses auto-hébergée pour les formulaires de commande.** Vous tapez le début d'une
adresse, PlaceSonar répond avec celles où l'on peut livrer : numéro, rue, code postal, ville, coordonnées.
Aucun tiers ne voit ce que tapent vos clients, et rien n'est facturé à la requête.

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/widget.fr.png">
    <img src="docs/widget.fr.gif" width="744" alt="Un formulaire de livraison : on tape « 8 rue de la paix paris », les suggestions apparaissent sous le champ, la première est choisie, et l'adresse, le code postal 75002 et la ville de Paris se remplissent">
  </picture>
</p>

- **Pensé pour la livraison** : les commerces, arrêts de bus et monuments s'effacent devant les vraies
  adresses. Le numéro tapé est conservé même quand la carte ne le connaît pas, et signalé comme non vérifié.
- **Le monde entier**, à partir des données d'[OpenStreetMap](https://www.openstreetmap.org/), mises à jour
  automatiquement. Ou un seul pays, sur une petite machine.
- **Encore meilleur en France**, avec la base d'adresses officielle comme
  [seconde source facultative](#base-adresse-nationale-facultative) : 96 % de 294 adresses réelles
  d'entreprises figurent parmi les 8 suggestions.
- **Peut être appelé depuis une page web sans risque** : des jetons signés pour un seul site et de courte
  durée, des quotas par boutique et par visiteur.
- **Prêt pour votre formulaire** : un petit [composant](widget/README.md) sans dépendance, utilisable au
  clavier et avec un lecteur d'écran.
- **Chaque point est expliqué** : la page de test montre pourquoi une suggestion passe avant une autre, et
  tous les poids sont modifiables.

## Démarrage rapide

Il vous faut Docker avec le plugin compose, et 3 Go de mémoire libre.

```bash
git clone https://github.com/PlaceSonar/placesonar.git
cd placesonar
scripts/quickstart.sh                          # Luxembourg, 67 Mo
# ou : scripts/quickstart.sh europe/france-monacco   (5 Go)
```

Le script affiche le lien d'une page de test. Pour un vrai déploiement, voir [Déploiement](#déploiement) ;
pour l'utiliser dans votre site, voir le [guide d'intégration](#guide-dintégration).

## Comment ça marche

Un petit **service Go** (`placesonar`) est placé devant un géocodeur
**[Photon](https://github.com/komoot/photon)** privé (OpenStreetMap, OpenSearch). Il **note** les candidats
pour ne faire remonter que les adresses livrables, et **met en cache** les résultats triés dans **Redis**.

Il expose un **unique point d'entrée métier**, `GET /suggestion`, directement sur un port HTTP.
Le service Go est le **seul client** de Photon. Placez devant lui **votre propre frontal** (proxy inverse qui
termine le TLS, interface, limitation de débit en périphérie…) selon les besoins de votre déploiement.

```
  :8080 (local, HTTP simple)                     :2322 interne
client ──────────────────▶  placesonar (Go)  ───────────────▶  photon
 (votre frontal : TLS,     · jetons HMAC                      (OpenSearch,
  interface, limitation     · cache Redis                      index planète,
  de débit… facultatif)     · score                            mise à jour auto 24 h,
                            · recherche en deux passes         bascule atomique)
                                 │
                                 ▼
                            redis  (simple cache, LRU, sans persistance)
```

Conteneurs (`docker-compose.yml`) : **photon**, **redis**, **placesonar**. Pour la France, la base
d'adresses officielle peut être ajoutée comme seconde source : voir
[Base Adresse Nationale](#base-adresse-nationale-facultative).

---

## Sommaire

- [L'API `/suggestion`](#lapi-suggestion)
- [Score et choix des résultats](#score-et-choix-des-résultats)
- [Authentification (jetons HMAC)](#authentification-jetons-hmac)
- [La console de démonstration](#la-console-de-démonstration)
- [Photon (le géocodeur)](#photon-le-géocodeur)
- [Base Adresse Nationale (facultative)](#base-adresse-nationale-facultative)
- [Configuration (`.env`)](#configuration-env)
- [Déploiement](#déploiement)
- [Exploitation](#exploitation)
- [Guide d'intégration](#guide-dintégration)
- [Licence des données](#licence-des-données)
- [Limites connues](#limites-connues)
- [Contribuer et licence](#contribuer-et-licence)

---

## L'API `/suggestion`

### `GET /suggestion`

En-tête obligatoire : **`X-PlaceSonar-Token`** (un paramètre d'URL `?t=` est aussi accepté, mais déconseillé :
il finit dans les journaux).

| Paramètre | Type | Obligatoire | Défaut | Règle |
|---|---|---|---|---|
| `q` | string | **oui** | — | Texte de l'adresse en cours de frappe. Refusé s'il est vide une fois les espaces retirés, ou s'il dépasse environ 120 caractères. |
| `lang` | string | non | *auto* | `fr` / `en` / `de` ; toute autre valeur → aucun `lang` envoyé à Photon (auto). |
| `countrycode` | string | non | — | ISO 3166-1 alpha-2 (par exemple `fr`), mis en minuscules, transmis à Photon. |
| `limit` | int | non | `8` | Ramené entre **1 et 20**. Appliqué seulement en sortie (voir la mise en cache). |
| `debug` | `1` | non | — | Ajoute au corps de la réponse `200` le détail du score (voir plus bas). |

### `200 OK`

```json
{
  "query": "12 rue de la paix",
  "lang": "fr",
  "countrycode": "fr",
  "count": 1,
  "cached": false,
  "suggestions": [
    {
      "label": "12 Rue de la Paix, 75002 Paris, France",
      "housenumber": "12", "street": "Rue de la Paix",
      "postcode": "75002", "city": "Paris", "district": null,
      "state": "Île-de-France", "country": "France", "countrycode": "FR",
      "lat": 48.8689, "lon": 2.3299, "type": "house", "score": 2690
    }
  ]
}
```

- `cached` : `true` quand la réponse vient de Redis.
- `score` : le score de livrabilité (plus il est haut, meilleure est l'adresse). Il ne sert qu'à comparer
  les résultats d'une même requête ; ne codez pas de seuil en dur.
- `housenumber_unverified` : présent (`true`) quand OpenStreetMap connaît la rue mais pas le numéro :
  `housenumber` est alors celui que l'utilisateur a tapé, et `lat`/`lon` sont ceux de la rue. L'adresse est
  très souvent juste, mais rien ne confirme le numéro : ne la refusez pas, et ne la présentez pas non plus
  comme vérifiée.
- `type` : ce qu'OpenStreetMap connaît, `house`, `street` (places comprises ; avec un numéro non vérifié, ou
  sans numéro), `locality` (un hameau donne son nom à `street`, un quartier seulement quand un numéro a été
  tapé devant) ou `city` (seul `city` est rempli, et `postcode` quand il n'y en a qu'un).
- Les lieux de même nom sont distingués dans `label` par leur département ou leur région
  (`Saint-Denis, Aude, France`).
- Dans une suggestion, `countrycode` est en majuscules, comme Photon le renvoie.
- `source` : `"ban"` quand l'adresse vient de la
  [Base Adresse Nationale](#base-adresse-nationale-facultative), absent sinon.

**Le mode debug (`?debug=1`)** ajoute, pour chaque suggestion, `osm_key` / `osm_value` et un
`score_breakdown` (`[{rule, points, detail}]`), ainsi qu'un bloc `debug` à la racine :
`{ cache_key, photon_requests:[{url, params}], photon_raw:<GeoJSON brut de Photon>,
latency_ms:{photon, total}, scoring_version }` (plus `ban_raw` et
`latency_ms.ban` avec la BAN).

### Autres réponses

| Code | Cas |
|---|---|
| `204 No Content` | Photon n'a rien renvoyé (saisie partielle, adresse inexistante). En cache pour une courte durée. |
| `400 Bad Request` | `q` absent, vide ou trop long. |
| `401 Unauthorized` | `X-PlaceSonar-Token` absent ou invalide. |
| `414 URI Too Long` | Paramètres d'URL de plus de 4 Ko (contrôlés avant le jeton). |
| `429 Too Many Requests` | Quota de la boutique ou de l'adresse IP du client dépassé (voir [Quotas](#quotas)). |
| `502 Bad Gateway` | Photon injoignable ou illisible. |
| `503 Service Unavailable` | Trop de recherches en cours (voir [Surcharge](#surcharge)). |
| `504 Gateway Timeout` | Photon trop lent (délai dépassé). |

`GET /health` (sans authentification) interroge Redis et Photon ; le healthcheck de Docker s'en sert
(`/placesonar -healthcheck`). Il renvoie `503` quand Photon est en panne, et `200` avec
`"status": "degraded"` quand seuls Redis ou la BAN le sont : le service répond toujours, surveillez ce champ.

**Sans Redis**, le service continue de répondre directement depuis Photon : une lecture du cache est coupée
après 250 ms, les écritures se font après la réponse, et après 3 échecs de suite Redis est ignoré pendant 5 s.

---

## Score et choix des résultats

Le service ne se fie **pas** à `osm_key`/`osm_value` seuls : il évalue la capacité de chaque résultat de
Photon à remplir une **adresse e-commerce livrable**. Le score **ne fait que classer** les résultats ; il ne
filtre jamais par seuil. C'est la liste triée complète (20 au plus) qui est mise en cache.

### Recherches Photon et mise en cache

- Photon est **toujours interrogé avec `limit=20`**, quel que soit le `limit` du client. Celui-ci ne fait
  que tronquer la liste déjà triée et déjà en cache. → un seul aller-retour vers Photon couvre tous les
  `limit` pour un même `q`.
- La **clé de cache ne contient pas `limit`** : `psn:<scoring_version>:<q normalisé>|<lang>|<countrycode>`.
- Quand `q` **commence par un numéro** (`12`, `12 bis`, `12B`, `12-14`), le service lance **deux recherches
  Photon simultanées**, la requête complète *et* la requête sans le numéro de tête, puis les **réunit**.
  Sinon (y compris avec un code postal en tête), une seule recherche est lancée. Si seule la seconde
  recherche échoue, le résultat incomplet est servi mais **pas mis en cache**.
- Quand `q` contient un **complément** (`bâtiment B`), ces recherches se font sans lui, et une de plus se fait
  avec `q` en entier. La BAN, si elle est activée, est aussi interrogée des deux façons.
- Des requêtes identiques et simultanées **partagent une seule recherche**, qui se poursuit quand le client
  qui l'a lancée s'en va.
- Les résultats sont **dédoublonnés** :
  - par coordonnées et propriétés (même objet renvoyé par les deux recherches) ;
  - par **adresse** (après le score) : les libellés identiques n'en font plus qu'un, et une rue est retirée
    quand la liste contient la même rue avec **le numéro tapé par l'utilisateur** (`27 Rue X, Ville` couvre
    `Rue X, Ville` pour la requête `27 rue x`). Tout autre numéro laisse la rue dans la liste ;
  - les lieux de même libellé sont **gardés** quand leur département (ou leur région) diffère et qu'ils sont
    à plus de 10 km l'un de l'autre.
- **Numéro tapé inconnu d'OpenStreetMap** : la rue est proposée avec ce numéro, signalé par
  `housenumber_unverified`. Le numéro doit être juste avant la rue, ou juste après dans les pays où c'est
  l'usage (`Hauptstrasse 12`) ; ailleurs, ce peut être un code postal. Quand le numéro est connu sur un autre
  tronçon de la même rue, seul ce tronçon le reçoit.

### Comment une requête est lue

La requête est lue **au regard de chaque résultat**, car un mot peut jouer des rôles différents : dans
`rue du 8 mai 1945`, `8` appartient à la rue, pas à l'adresse.

- **Complément** : ce qui dit où aller une fois à l'adresse est mis de côté avant la recherche, au début de la
  requête ou après la rue : un élément et son code (`bâtiment B`, `appt 12`, `esc. 2`, `flat 3`), un étage
  (`2e étage`, `rdc`), ou un nom après `chez`, `résidence`, `immeuble`… `14 rue saint honore paris bâtiment B`
  donne la même adresse que sans `bâtiment B`. Le complément n'est pas renvoyé. Une rue qui le porte dans son
  nom (`Résidence du Parc Bâtiment B`) passe en premier.
- **Numéro** : le nombre placé au début, sinon le premier nombre hors de la rue
  (`Hauptstrasse 12`). `12 bis` = `12bis` ; `12` face à `12 bis` est neutre ; `12-16` couvre 12, 14
  et 16. Les nombres de 5 chiffres ou plus sont des codes postaux.
- **Code postal et ville** : cherchés dans ce qui reste une fois le numéro et la rue retirés, si bien que
  `rue de Lyon` ne désigne pas la ville de Lyon.
- **`st`** : un saint ou une rue, selon le résultat (`St Denis`, `Main St`). Les lettres comme
  `œ`, `ß` ou `ł` correspondent à `oe`, `ss` et `l`.
- **Mots sans correspondance** : les mots tapés qui ne se trouvent nulle part dans le résultat. C'est ce qui
  maintient `12 rue victor hugo lyon` à Lyon, même quand OpenStreetMap ne connaît de n° 12 qu'ailleurs.
- **La rue tapée** : ses mots se suivent dans la requête, ou la requête en est le début, et aucun mot tapé ne
  manque au résultat. `14 rue saint honore paris` donne la rue Saint-Honoré, même signalée
  `housenumber_unverified`, avant les rues qui contiennent seulement ces mots
  (`14 Rue du Faubourg Saint-Honoré`). La même rue avec un numéro connu passe toujours en premier.

### Barème

```
score = complétude + type_de_couche_photon + pays + correspondance_du_texte + signaux_osm
        − pénalité_de_bruit_osm +/− règles_de_commande
```

| Bloc | Exemples |
|---|---|
| **Complétude** | numéro +250 (seulement si c'est celui qui a été tapé), rue +200, code postal +120 (toujours pour une ville : les grandes en ont plusieurs), ville +120, code pays +60, coordonnées +80 |
| **Couche Photon** (`type`) | house +250, street +170, locality +70, city +60, district +30, county −120, state −150, country −200, autre −100 |
| **Pays** (asymétrique) | correspondance exacte +200, mauvais pays −500, absent alors qu'il est attendu −50, présent sans être demandé +40, absent sans être demandé −20 |
| **Correspondance du texte** avec la requête tapée | même numéro +150, numéro différent −300, numéro non tapé −150 ; rue reconnue +250 (+600 de plus pour celle qui est tapée, après un numéro), très différente −80 ; tous les mots présents +300, ou comme préfixes +200 ; ville dans la requête +40 ; même code postal +150 (la moitié pendant la frappe) ; mot sans correspondance −400 chacun (2 au plus) ; requête = nom de la ville +700, ou son début +500 ; requête commençant par le nom entier d'un hameau +150 ; rue qui porte le complément tapé dans son nom +1300 |
| **Signaux OSM** | building +80, highway +60, place +20, valeur residential +30 |
| **Pénalité de bruit OSM** | tourism/historic/railway/natural/waterway −150, leisure −120, amenity/man_made −80, shop/office/craft −60 |
| **Règles de commande** | ni rue ni numéro (city, locality et district exemptés) −250 ; rue sans ville −80 ; `house` sans numéro (arrêt de bus, bâtiment nommé) −250 |

**Chacun de ces poids est configurable** par les variables d'environnement `PLACESONAR_W_*` (voir
[Configuration](#configuration-env)) ; les valeurs par défaut sont celles du tableau. `scoring_version` (une
empreinte des poids, des filtres Photon et d'une version de la logique) fait partie de la clé de cache :
**tout changement invalide donc le cache automatiquement**.

### Filtres des requêtes Photon

Chaque requête envoyée à Photon contient :
- `layer=` avec les **couches livrables** (`PLACESONAR_PHOTON_LAYERS`, par défaut
  `street,house,locality,city`) ;
- des **exclusions** `osm_tag=!key` pour les points d'intérêt qui ne sont pas des adresses
  (`PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS`, par défaut `amenity,shop,tourism,man_made,railway`).

---

## Authentification (jetons HMAC)

L'accès est protégé par un **jeton HMAC de courte durée**, validé **dans le service Go** (en cas de doute, il
refuse). Le secret de signature (`PLACESONAR_HMAC_SECRET`) est partagé avec ce qui émet les jetons (par
exemple le serveur de votre boutique) et ne quitte jamais le côté serveur.

### Spécification du jeton

- **Algorithme** : HMAC-SHA256 ; la clé est la **chaîne** du secret.
- **Encodage** : base64url, **sans remplissage** (padding).
- **Format** : `base64url(payloadJson) + "." + base64url( HMAC_SHA256(secret, base64url(payloadJson)) )`.
  Attention, le HMAC est calculé sur le segment **encodé**.
- Contenu d'un **jeton navigateur** : `{ "o": "<origine exacte>", "sid": "<id de la boutique>", "exp": <unix s> }`.
  Il est lié à l'`Origin` de la requête (ou au `Referer` quand le navigateur n'envoie pas d'`Origin`,
  c'est-à-dire lors d'un appel sur la même origine).
- Contenu d'un **jeton serveur** : `{ "aud": "server", "sid": "<id>", "exp": <unix s>, "ip": "<facultatif>" }`.
  Aucun contrôle de l'`Origin` ; il peut être lié à une adresse IP. Réservé aux appels de serveur à serveur,
  aux tâches cron et aux scripts (s'il fuite, il marche de partout).
- **Transport** : en-tête `X-PlaceSonar-Token` (ou `?t=`).
- **Rotation** : le service accepte aussi `PLACESONAR_HMAC_SECRET_PREV`, ce qui permet de changer de clé sans
  interruption.
- L'adresse IP du client, utilisée pour lier un jeton serveur et pour les quotas, est lue dans `X-Real-IP`,
  que **votre** proxy inverse doit définir (et retirer de ce qu'envoie le client). Si le service est exposé
  directement, `X-Real-IP` peut être falsifié.

Générez des jetons de test avec [`scripts/gen-token.sh`](scripts/gen-token.sh) (il lit le secret dans
`.env`) :

```bash
# Jeton navigateur (lié à l'Origin) :
scripts/gen-token.sh https://shop.example shop123 600
# Jeton serveur (sans Origin) :
scripts/gen-token.sh --server my-client 3600 [ipAutorisée]
```

### CORS

`/suggestion` peut être appelé depuis n'importe quelle page : les requêtes préliminaires (preflight)
reçoivent une réponse, et toutes les réponses, erreurs comprises, portent `Access-Control-Allow-Origin: *`.
En soi, cela n'ouvre rien : un jeton navigateur ne marche que depuis l'origine pour laquelle il a été signé.
Si votre frontal ajoute déjà des en-têtes CORS, mettez `PLACESONAR_CORS=false` (ou retirez-les du frontal) :
les navigateurs refusent les en-têtes en double.

### Quotas

Un jeton navigateur est public : n'importe qui peut le copier depuis une page de la boutique. Les requêtes
faites avec un tel jeton sont limitées **par adresse IP du client** (`PLACESONAR_RATE_IP`, 10/s) puis **par
boutique** (`PLACESONAR_RATE_SHOP`, 20/s, selon `sid`), avec des pointes au double de ce débit. Au-delà, la
réponse est `429` avec `Retry-After`, et une ligne est écrite dans les journaux chaque minute
(`rate limit reached by …`).

- **Les jetons serveur sont exemptés** : gardez-les sur vos serveurs.
- **Le quota par IP a besoin de `X-Real-IP`**, défini par votre frontal. Quand l'adresse est privée (frontal
  qui ne l'envoie pas), le quota par IP est ignoré, sinon tous les clients se le partageraient. Un frontal
  placé sur une adresse *publique* doit envoyer `X-Real-IP`, ou il faut mettre `PLACESONAR_RATE_IP=0`.
- Les compteurs sont en mémoire : ils ne dépendent pas de Redis, repartent de zéro avec le service, et sont
  propres à chaque instance.

### Surcharge

Au plus `PLACESONAR_PHOTON_CONCURRENCY` (16) recherches tournent en même temps, tous clients confondus. Quand
aucune place ne se libère en 300 ms, la réponse est `503` avec `Retry-After` ; les réponses en cache restent
servies. Photon continue ainsi à travailler à pleine vitesse et le service se rétablit aussitôt. Cela ne
distingue pas les attaquants des clients : lors d'une attaque massive menée avec les jetons de nombreuses
boutiques et depuis de nombreuses adresses, les clients reçoivent eux aussi des `503`, et le filtrage doit se
faire dans votre frontal.

---

## La console de démonstration

![La page de test : les suggestions pour une adresse en cours de frappe, avec leur score](docs/demo.jpg)

Une console en JavaScript pur, d'un seul fichier, se trouve dans [`demo/index.html`](demo/index.html). Elle
n'utilise que `GET /suggestion`. C'est un outil de mise au point : tapez une adresse et observez les
suggestions notées, ainsi qu'un volet de debug complet (requête et **filtres Photon**, indicateurs de la
réponse, jeton décodé, JSON brut, commande `curl` reproductible, **détail du score** de chaque résultat, et
GeoJSON brut et **non trié** de Photon). Elle est en anglais ou en français, et ne charge rien depuis d'autres
sites.

[`scripts/quickstart.sh`](#démarrage-rapide) la démarre tout seul. Pour l'ajouter à une installation en
marche, utilisez les commandes ci-dessous, puis ouvrez <http://localhost:8081> et collez un jeton serveur :

```bash
docker compose --profile demo up -d --no-deps demo
scripts/gen-token.sh --server demo 3600       # la première ligne est le jeton
docker compose --profile demo rm -sf demo     # supprimer la console
```

Elle n'écoute que sur la machine elle-même (`PLACESONAR_DEMO_PORT`) ; depuis une autre, passez par un tunnel
SSH : `ssh -L 8081:localhost:8081 <serveur>`. Le jeton est conservé dans le `localStorage` du navigateur.

---

## Photon (le géocodeur)

Photon est un géocodeur autonome bâti sur **OpenSearch** (il n'utilise *pas* GraphHopper comme moteur). Ce
déploiement utilise l'**index préconstruit de GraphHopper** (téléchargement et extraction) plutôt qu'une
construction depuis Nominatim : c'est le compromis le plus simple et le plus robuste pour la planète (ni
PostgreSQL ni import ; en contrepartie, des données fraîches d'environ une semaine et non en quasi temps
réel).

### Machine requise (planète)

| Ressource | Recommandation |
|---|---|
| **Disque** | ~200–250 Go libres (index de ~95 Go, plus l'espace de préparation pendant la bascule), **SSD/NVMe** vivement conseillé |
| **RAM** | 64 Go ou plus dans l'idéal (marche avec moins, mais plus lentement ; attention à `PHOTON_HEAP`) |
| **Réseau** | premier téléchargement de plusieurs heures (~64 Go compressés) |
| Docker | Docker Engine et le plugin `docker compose` |

### Mise à jour automatique des données (toutes les 24 h)

Elle est pilotée de l'intérieur par [`photon/entrypoint.sh`](photon/entrypoint.sh) : à chaque
`UPDATE_INTERVAL`, le script lit le MD5 distant de l'archive ; s'il n'a pas changé → aucun téléchargement ;
sinon, il télécharge et extrait l'archive au fil de l'eau dans un dossier de préparation pendant que
l'instance en service continue de répondre (EN PARALLÈLE), puis **bascule** et redémarre la JVM. Le conteneur
Photon et son volume `photon_data` ne sont **jamais touchés** par les reconstructions de `placesonar` :
l'index de la planète n'est donc pas retéléchargé lors des déploiements de l'application.

- **Coupures** : l'archive est téléchargée par morceaux (`DOWNLOAD_CHUNK_MB`), chacun étant retenté
  séparément (environ 25 min de coupure tolérées par défaut). Redémarrer le conteneur recommence le
  téléchargement depuis le début.
- **Bascule** : Photon est complètement arrêté avant que les dossiers soient renommés.
- **Retour arrière** : l'index précédent n'est supprimé qu'une fois que le nouveau répond. Après 3 plantages,
  ou `VALIDATION_TIMEOUT` sans réponse, il est rétabli et la version fautive n'est plus téléchargée
  (`WARNING: version … was rejected` dans les journaux, à chaque vérification).
- **Arrêt imprévu** : un conteneur tué à n'importe quel moment de la bascule la reprend au démarrage suivant.

Le superviseur a ses propres tests (fausse JVM, miroir défaillant ; Docker seulement, moins d'une minute une
fois l'image construite) : `python3 photon/tests/run.py`.

> Pour essayer vite sans la planète : faites pointer `DUMP_URL` vers l'extrait d'un petit pays dans `.env`,
> par exemple Andorre (2 Mo)
> `https://download1.graphhopper.com/public/europe/andorra/photon-db-andorra-1.0-latest.tar.bz2`.

---

## Base Adresse Nationale (facultative)

La [BAN](https://adresse.data.gouv.fr) est la base officielle des adresses françaises. OpenStreetMap connaît
la plupart des rues de France, mais il lui manque beaucoup de numéros et de hameaux ; la BAN les a. Elle est
interrogée avec [Addok](https://github.com/addok/addok), à côté de Photon et seulement pour les requêtes avec
`countrycode=fr`. **Elle est désactivée par défaut.**

Mesuré sur la France entière, avec 294 adresses d'entreprises tirées au hasard dans le répertoire SIRENE et
tapées en entier :

| | Photon seul | avec la BAN |
|---|---|---|
| Bonne adresse parmi les 8 suggestions, numéro confirmé | 157 (53 %) | 265 (90 %) |
| … ou numéro `housenumber_unverified` | 274 (93 %) | 283 (96 %) |

Elle coûte environ **4 Go de mémoire** (prévoyez-en 6) et 3,3 Go de disque (6 Go de plus pendant une mise à
jour). Pour l'activer, mettez `PLACESONAR_BAN_URL=http://addok:7878` dans `.env`, puis :

```bash
docker compose --profile ban up -d --no-deps ban-data ban-redis addok placesonar
```

L'index (2,5 Go) est d'abord téléchargé. Pour le rafraîchir, tous les mois par exemple :

```bash
docker compose --profile ban run --rm --no-deps -e BAN_UPDATE=1 ban-data   # le service continue de tourner
docker compose --profile ban restart ban-redis addok                       # Photon seul pendant ~1 min
```

Pour la désactiver, videz `PLACESONAR_BAN_URL`, lancez `docker compose up -d --no-deps placesonar`, puis
`docker compose --profile ban rm -sf ban-data ban-redis addok`.

- **Elle ne bloque jamais la réponse** : passé `PLACESONAR_BAN_TIMEOUT_MS`, ou quand Addok est en panne,
  Photon répond seul, et ce résultat n'est mis en cache que pour une courte durée. Après 3 échecs de suite,
  Addok est ignoré pendant 5 s. À l'inverse, la BAN répond seule quand Photon est en panne.
- Les villes viennent toujours de Photon seul, qui les classe par importance.
- L'image d'Addok est construite depuis [`ban/`](ban/) : celle de la BAN date d'octobre 2022 et écrit dans ses
  journaux toutes les adresses tapées. Reconstruisez-la de temps en temps pour les correctifs de sécurité de
  Python et de Debian (`docker compose --profile ban build --pull addok`, puis `up -d --no-deps addok`).
- `addok-fr` et `addok-france` doivent rester aux versions qui ont construit l'index, voir
  `ban/requirements.txt`. Après y avoir changé une version, ou si les numéros confirmés deviennent rares
  après un rafraîchissement, vérifiez que `13 rue de la paix 75002 paris` donne toujours un numéro sans
  `housenumber_unverified`.

---

## Configuration (`.env`)

Copiez `.env.example` vers `.env` et adaptez-le. Le service `placesonar` le lit par `env_file: .env` ; les
autres ne reçoivent que les variables qui les concernent, jamais le secret HMAC. (Les adresses internes du
service Go, `PLACESONAR_PHOTON_URL`, `PLACESONAR_REDIS_ADDR` et `PLACESONAR_LISTEN_ADDR`, sont aussi fixées
dans `docker-compose.yml` : les liaisons sont ainsi correctes même si `.env` les omet.)

**Service et infrastructure**

| Variable | Défaut | Rôle |
|---|---|---|
| `PLACESONAR_HMAC_SECRET` | *(obligatoire)* | Secret HMAC (`openssl rand -hex 32`) ; partagé avec ce qui émet les jetons. |
| `PLACESONAR_HMAC_SECRET_PREV` | *(vide)* | Second secret accepté pendant une rotation. |
| `PLACESONAR_PHOTON_URL` | `http://photon:2322` | URL de base de Photon (dont le service est le seul client). |
| `PLACESONAR_PHOTON_TIMEOUT_MS` | `1500` | Délai maximal de chaque appel à Photon. |
| `PLACESONAR_PHOTON_LIMIT` | `20` | Limite fixe envoyée à Photon. |
| `PLACESONAR_PHOTON_CONCURRENCY` | `16` | Recherches en cours en même temps (`0` = sans plafond), voir [Surcharge](#surcharge). |
| `PLACESONAR_BAN_URL` | *(vide)* | URL de base d'Addok, voir [Base Adresse Nationale](#base-adresse-nationale-facultative). Vide = désactivée. |
| `PLACESONAR_BAN_TIMEOUT_MS` | `500` | Temps laissé à Addok. |
| `BAN_WORKERS` | `4` | Processus d'Addok. |
| `BAN_DATA_URL` | adresse.data.gouv.fr | Index d'Addok à télécharger. |
| `PLACESONAR_REDIS_ADDR` | `redis:6379` | Adresse de Redis. |
| `PLACESONAR_REDIS_DB` | `0` | Numéro de la base Redis. |
| `PLACESONAR_REDIS_MAXMEMORY` | `20gb` | `maxmemory` de Redis (substitution de compose ; éviction LRU, sans persistance). |
| `PLACESONAR_CACHE_TTL_POSITIVE` | `120h` | Durée de vie des résultats en cache (5 jours ; `0` = pas de cache). |
| `PLACESONAR_CACHE_TTL_NEGATIVE` | `60s` | Durée de vie des absences de résultat en cache (`0` = pas de cache). |
| `PLACESONAR_DEFAULT_LIMIT` | `8` | `limit` par défaut. |
| `PLACESONAR_CORS` | `true` | En-têtes [CORS](#cors) sur `/suggestion`. |
| `PLACESONAR_RATE_SHOP` / `PLACESONAR_RATE_IP` | `20` / `10` | [Quotas](#quotas), en requêtes par seconde (`0` = sans limite). |
| `PLACESONAR_LISTEN_ADDR` | `:8080` | Adresse d'écoute HTTP du service Go (dans le conteneur). |
| `PLACESONAR_PORT` | `8080` | Port de la machine sur lequel docker-compose publie le service Go. |
| `PLACESONAR_BIND` | `127.0.0.1` | Adresse de ce port : cette machine seulement. Pour un frontal sur un autre serveur, l'adresse privée de celui-ci ; Docker contourne `ufw`, évitez `0.0.0.0`. |
| `PLACESONAR_REDIS_MEMORY_LIMIT` | `24gb` | Limite de mémoire du conteneur Redis, 20 % au-dessus de `PLACESONAR_REDIS_MAXMEMORY`. |
| `PLACESONAR_DEMO_PORT` | `8081` | Port local de la [console de démonstration](#la-console-de-démonstration). |

**Filtres Photon**

| Variable | Défaut | Rôle |
|---|---|---|
| `PLACESONAR_PHOTON_LAYERS` | `street,house,locality,city` | Couches livrables (liste séparée par des virgules). |
| `PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS` | `amenity,shop,tourism,man_made,railway` | Clés osm exclues (le client ajoute le préfixe `!`). |

`PLACESONAR_STOP_WORDS` remplace la liste des petits mots ignorés quand la saisie est comparée à une rue ou à
une ville (`de`, `la`, `of`, `the`…).

**Poids du score** : chaque poids du [barème](#barème) peut être redéfini :
`PLACESONAR_W_COMPLETENESS_*`, `PLACESONAR_W_TYPE_*`, `PLACESONAR_W_COUNTRY_*`, `PLACESONAR_W_TEXT_*`,
`PLACESONAR_W_OSM_*`, `PLACESONAR_W_SOURCE_BAN`, `PLACESONAR_W_NOISE_*`, `PLACESONAR_W_RULE_*` (liste complète,
avec les valeurs par défaut, dans `.env.example`). Une valeur qui n'est pas un entier arrête le service au
démarrage, en donnant son nom.

**Image Photon**

| Variable | Défaut | Rôle |
|---|---|---|
| `PHOTON_VERSION` | `1.2.0` | Version du jar Photon (tag de publication de komoot). |
| `PHOTON_REGION` | `planet` | Couverture. |
| `PHOTON_HEAP` | `8G` | Tas de la JVM (à augmenter selon la RAM). |
| `PHOTON_MEMORY_LIMIT` | `0` (aucune) | Limite de mémoire du conteneur. Elle comprend le cache de pages : trop basse, Photon est lent. |
| `UPDATE_INTERVAL` | `24h` | Intervalle entre deux recherches de mise à jour. |
| `INITIAL_DOWNLOAD` | `true` | Télécharger l'index quand le volume est vide. |
| `BASE_URL` / `DUMP_URL` | graphhopper | Source de l'archive / archive précise à utiliser à la place. |
| `VALIDATION_TIMEOUT` | `900` | Secondes laissées à un nouvel index pour répondre avant le retour arrière. |
| `DOWNLOAD_CHUNK_MB` / `DOWNLOAD_MAX_RETRIES` | `256` / `10` | Taille d'un morceau / nombre de nouveaux essais par morceau. |
| `ENABLE_METRICS` | `false` | Métriques Prometheus de Photon (`/metrics`), sur le réseau interne seulement. |

---

## Déploiement

Les étapes ci-dessous supposent un VPS **Debian** neuf avec **Docker et le plugin compose** installés,
`vm.max_map_count=262144` réglé (requis par OpenSearch, le moteur de Photon), et assez de disque et de RAM
(voir [Machine requise](#machine-requise-planète)). Le TLS, un nom de domaine public et toute interface sont
**hors du périmètre** : placez votre propre frontal (nginx, Caddy, Traefik, un répartiteur de charge…) devant
le port publié du service Go.

### 1. Configurer `.env`

```bash
git clone https://github.com/PlaceSonar/placesonar.git
cd placesonar
cp .env.example .env
# à définir au minimum : PLACESONAR_HMAC_SECRET (openssl rand -hex 32), PHOTON_HEAP, PLACESONAR_PORT
```

### 2. Démarrer

```bash
docker compose up -d          # photon télécharge ensuite la planète (des heures, suivez les journaux)
```

Les trois conteneurs démarrent en même temps. Tant que l'index n'est pas prêt, `photon` et `placesonar` sont
signalés `unhealthy` et `/suggestion` répond `502` : c'est normal, il n'y a rien à redémarrer. Ne recréez pas
`photon` pendant ce temps, le téléchargement repartirait du début.

### 3. Vérifier

```bash
docker compose ps                                         # tous healthy une fois l'index prêt
docker compose exec placesonar /placesonar -healthcheck   # code de sortie 0 une fois Photon prêt

TOK=$(./scripts/gen-token.sh --server test 600)     # jeton serveur : curl n'a pas besoin d'Origin
curl -s -H "X-PlaceSonar-Token: $TOK" \
  "http://localhost:8080/suggestion?q=12+rue+de+la+paix&countrycode=fr&limit=5&debug=1"
# sans jeton → 401 · q vide → 400 · aucun résultat → 204
```

---

## Exploitation

```bash
docker compose ps
docker compose logs -f placesonar          # service Go (au démarrage : photon, redis, version du score)
docker compose logs -f photon              # superviseur et Photon (téléchargement, bascule)
```

Les recherches Photon qui échouent sont journalisées avec leur cause (`search failed: …`), une fois toutes les
10 s au plus et sans l'adresse en cours de frappe.

**Déployer une modification du code de `placesonar` (sans toucher à Photon ni à Redis) :**

```bash
git pull
docker compose build placesonar
docker compose up -d --no-deps placesonar
```

Les requêtes en cours se terminent avant l'arrêt de l'ancien conteneur. Les nouvelles sont refusées jusqu'à ce
que le nouveau conteneur écoute (une seconde ou deux) : si cela compte pour vous, faites-les retenter par votre
frontal.

> Un simple `docker compose up -d` ne recrée **photon** que si l'une de ses propres variables a changé (voir le
> tableau *Image Photon*). `--no-deps <service>` le garantit.

**Lancer toutes les vérifications** (tests, qualité des suggestions, fichiers de déploiement, superviseur de
Photon), avant chaque commit ; il ne faut que Docker, bash et python3 :

```bash
scripts/check.sh        # ou une seule partie : go, deploy, photon, widget
```

Le contrôle de qualité rejoue 278 adresses, villes et hameaux réels de France sur des réponses enregistrées de
Photon et d'Addok, et échoue quand il en trouve moins qu'avant, ou moins en première position
(`placesonar/internal/server/quality_test.go`).

**Vider le cache Redis (à chaud, sans interruption) :**

```bash
docker compose exec redis redis-cli FLUSHALL ASYNC
```

C'est inutile en général : changer les poids du score, les filtres Photon ou la logique de dédoublonnage et de
recherche change `scoring_version`, ce qui invalide déjà les anciennes clés du cache.

---

## Guide d'intégration

L'API de géocodage est faite pour être appelée depuis les pages des boutiques. Les appels sont autorisés par un
jeton HMAC de courte durée, **émis côté serveur** par votre application (le secret n'arrive jamais dans le
navigateur) et **envoyé par la page** à chaque appel.

### Côté serveur (PHP) : émettre le jeton

```php
final class PlaceSonarToken {
    public function __construct(private string $secret) {}

    // Jeton navigateur, lié à l'origine de la boutique (sans chemin ni barre oblique finale).
    public function mint(string $origin, string $shopId, int $ttl = 600): string {
        $p   = self::b64url(json_encode(
            ['o' => $origin, 'sid' => $shopId, 'exp' => time() + $ttl],
            JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR));
        $sig = self::b64url(hash_hmac('sha256', $p, $this->secret, true));
        return "$p.$sig";
    }
    private static function b64url(string $b): string {
        return rtrim(strtr(base64_encode($b), '+/', '-_'), '=');
    }
}

// Jeton serveur (sans Origin), de serveur à serveur ou pour une tâche cron :
function placesonar_server_token(string $clientId, string $secret, int $ttl = 3600, ?string $ip = null): string {
    $claims = ['aud' => 'server', 'sid' => $clientId, 'exp' => time() + $ttl];
    if ($ip !== null) { $claims['ip'] = $ip; }
    $p   = rtrim(strtr(base64_encode(json_encode($claims, JSON_UNESCAPED_SLASHES)), '+/', '-_'), '=');
    $sig = rtrim(strtr(base64_encode(hash_hmac('sha256', $p, $secret, true)), '+/', '-_'), '=');
    return "$p.$sig";
}
```

Insérez le jeton au rendu de la page et exposez un petit point de renouvellement **protégé par la session**
(par exemple `GET /placesonar-token`, qui renvoie `{ "token": "...", "expiresIn": 600 }`), pour que les pages
restées longtemps ouvertes puissent le renouveler sur un `401`. Déterminez toujours `origin` et `shopId`
**côté serveur** (depuis la boutique ou la session), jamais depuis ce qu'envoie le client.

> Équivalent en **Node.js** : `b64url(crypto.createHmac('sha256', secret).update(p).digest())` avec
> le même contenu.

### Côté page : le composant prêt à l'emploi

[`widget/`](widget/README.md) (documentation en anglais) ajoute les suggestions à un formulaire d'adresse
existant : deux fichiers à copier, sans dépendance ni étape de compilation. Il gère le renouvellement du
jeton, le clavier, les lecteurs d'écran, les pannes et la mention des données.

```html
<link rel="stylesheet" href="/placesonar.css">
<script src="/placesonar.js"></script>
<script>
  PlaceSonar.attach({
    url: "https://geo.example.com",
    token: () => fetch("/placesonar-token").then((r) => r.json()).then((answer) => answer.token),
    input: "#address",
    fields: { address: "#address", postcode: "#postcode", city: "#city", country: "#country" },
    countrycode: "fr",
  });
</script>
```

Pour l'essayer sur cette machine : `python3 widget/example-server.py`, puis <http://localhost:8090>.

### Côté page : appeler `/suggestion` vous-même

```js
async function suggest(q) {
  const url = `https://geo.example.com/suggestion?` +
    new URLSearchParams({ q, limit: 8, lang: 'fr', countrycode: 'fr' });
  let r = await fetch(url, { headers: { 'X-PlaceSonar-Token': window.PLACESONAR_TOKEN } });
  if (r.status === 401) {                          // jeton expiré ou invalide
    window.PLACESONAR_TOKEN = await refreshToken();   // GET /placesonar-token sur VOTRE serveur
    r = await fetch(url, { headers: { 'X-PlaceSonar-Token': window.PLACESONAR_TOKEN } });
  }
  if (r.status === 204 || r.status === 429) return []; // aucune suggestion / trop rapide
  if (!r.ok) throw new Error(`PlaceSonar ${r.status}`);
  return (await r.json()).suggestions;             // [{ label, housenumber, street, city, lat, lon, score, ... }]
}
```

Quand la suggestion choisie porte `housenumber_unverified: true`, remplissez le formulaire comme d'habitude et
laissez le client corriger le numéro. Citez OpenStreetMap à côté des suggestions (voir
[Licence des données](#licence-des-données)).

Pour une bonne expérience : **attendez au moins 250 ms** après la dernière frappe (debounce), exigez **au moins
3 caractères**, et annulez la requête en cours (`AbortController`) quand l'utilisateur continue de taper.

| Statut | Signification | Que faire |
|---|---|---|
| `200` | OK | Afficher `suggestions`. |
| `204` | Aucune suggestion pour cette saisie | Vider la liste déroulante. |
| `400` | `q` vide ou trop long | Corriger la saisie. |
| `401` | Jeton absent, invalide ou expiré | Le renouveler et réessayer **une fois**. |
| `429` | Quota dépassé | L'ignorer : la frappe suivante refera la demande. |
| `502` / `503` / `504` | Photon indisponible / saturé / lent | Patienter puis réessayer. |

---

## Licence des données

Les adresses viennent d'**OpenStreetMap**, sous licence
[ODbL](https://opendatacommons.org/licenses/odbl/). Un géocodeur et les applications qui l'utilisent **doivent
citer OpenStreetMap**
([règles d'attribution](https://osmfoundation.org/wiki/Licence/Attribution_Guidelines)) : chaque boutique qui
montre les suggestions doit afficher cette mention, par exemple sous la liste :

```html
<small><a href="https://www.openstreetmap.org/copyright">© les contributeurs d'OpenStreetMap</a></small>
```

Si la [BAN](#base-adresse-nationale-facultative) est activée, citez-la aussi : sa
[Licence Ouverte 2.0](https://www.etalab.gouv.fr/licence-ouverte-open-licence/) demande la source et la date
des données (`docker compose exec addok cat /data/ready`), par exemple `Base Adresse Nationale, 29/12/2026`.

Les réponses enregistrées du contrôle de qualité (`placesonar/internal/server/testdata/`) sont des extraits des
deux bases, sous les mêmes licences.

---

## Limites connues

- **Ni frontal ni TLS fournis.** Le service Go parle en HTTP simple sur son port ; apportez votre propre proxy
  inverse (nginx, Caddy, Traefik, un répartiteur de charge…) pour le TLS, une interface et les contrôles en
  périphérie.
- **Les quotas et le plafond de recherches sont propres à chaque instance** ; les quotas ne couvrent que les
  jetons navigateur.
- **Bascule de l'index** : recharger l'index de la planète prend de quelques secondes à ~1–2 min, pendant
  lesquelles Photon est brièvement indisponible (le service Go renvoie `502`/`504` ; les clients doivent
  réessayer). Une bascule à chaud sans aucune interruption doublerait la RAM et n'est pas utilisée pour la
  planète.
- **La fraîcheur des données** dépend du rythme de publication de GraphHopper (environ une fois par semaine).
  Faire mieux demanderait une chaîne de construction Nominatim (non fournie ici).

---

## Contribuer et licence

Voir [CONTRIBUTING.md](CONTRIBUTING.md), et [SECURITY.md](SECURITY.md) pour les failles de sécurité (tous deux
en anglais). Le code est sous [licence MIT](LICENSE) ; les adresses ont [la leur](#licence-des-données).
