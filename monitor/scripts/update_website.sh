#!/bin/bash
# Docker variant of the old ~/update_website.sh:
#   - gnuplot.txt lives at /app/gnuplot.txt, log and cwd are /data
#   - the svg goes to /tmp so the bind-mounted data dir stays pristine
#   - index.html is written into the shared `webroot` volume, served by caddy
gnuplot /app/gnuplot.txt

# SITE_TITLE comes from the environment (.env); shown as <title> and <h1>
SITE_TITLE="${SITE_TITLE:-Temperatur}"

# FILENAME=website.html
FILENAME=/srv/webroot/index.html

cat >$FILENAME <<EOL
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>${SITE_TITLE}</title>
    <style>
        body {
            font-family: Arial, sans-serif;
            text-align: center;
            margin: 20px;
        }
        h1 {
            color: #333;
        }
        p {
            color: #555;
        }
        img {
            margin-top: 20px;
            max-width: 100%;
            height: auto;
        }
    </style>
</head>
<body>
    <h1>${SITE_TITLE}</h1>
    <p>Die aktuelle Temperatur betr&auml;gt
EOL
echo "$(/usr/local/bin/pcsensor-celsius)°C ($(date +%H:%M) Uhr).</p>">>$FILENAME
sed -n '2p;4,$p' /tmp/temperature.svg>>$FILENAME
cat >>$FILENAME <<EOL
</body>
</html>
EOL

rm /tmp/temperature.svg

