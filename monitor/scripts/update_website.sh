#!/bin/bash
# Renders the 7-day plot and writes /srv/webroot/index.html.
# cwd is /data (the bind-mounted data dir). WEBSITE_LANG (de|en) selects the
# page text and the gnuplot locale (weekday axis labels); SITE_TITLE is the
# site title. Both come from the gitignored .env.
SITE_TITLE="${SITE_TITLE:-Temperatur}"
WEBSITE_LANG="${WEBSITE_LANG:-de}"

if [ "$WEBSITE_LANG" = "en" ]; then
    INTRO="The current temperature is "
    TIME_NOTE=""
    GNUPLOT_LOCALE="en_US.UTF-8"
else
    INTRO="Die aktuelle Temperatur betr&auml;gt "
    TIME_NOTE=" Uhr"
    GNUPLOT_LOCALE="de_DE.UTF-8"
fi

# patch the locale into a runtime copy of the gnuplot script (the image
# generates both de_DE.UTF-8 and en_US.UTF-8)
sed "s/^set locale .*/set locale \"${GNUPLOT_LOCALE}\"/" /app/gnuplot.txt > /tmp/gnuplot-run.txt
gnuplot /tmp/gnuplot-run.txt

# FILENAME=website.html
FILENAME=/srv/webroot/index.html

cat >$FILENAME <<EOL
<!DOCTYPE html>
<html lang="${WEBSITE_LANG}">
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
    <p>${INTRO}
EOL
echo "$(/usr/local/bin/pcsensor-celsius)°C ($(date +%H:%M)${TIME_NOTE}).</p>">>$FILENAME
sed -n '2p;4,$p' /tmp/temperature.svg>>$FILENAME
cat >>$FILENAME <<EOL
</body>
</html>
EOL

rm /tmp/temperature.svg

