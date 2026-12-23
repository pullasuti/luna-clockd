package tui

// The settings as the web UI lists them: generated from index.html by
// tools/tuitest/fields.py --go, then finished by hand (the few fields the
// page hides behind another one live in settings.go). When the page's
// settings change, regenerate and diff; the order is the page's.

var settingsCards = []settingsCard{
	{
		name: "Clock face",
		fields: []settingsField{
			{"display.enabled", "Clock face", "bool", "", "", "", nil, ""},
			{"display.clock_24h", "24-hour", "bool", "", "", "", nil, ""},
			{"display.colon_blink", "Blinking colon", "bool", "", "", "", nil, ""},
			{"display.eyes", "Eyes", "bool", "", "", "", nil, ""},
			{"display.startup_animation", "Startup animation", "bool", "", "", "", nil, "Turning the clock face off or on takes effect after a restart."},
			{"display.digit_anim", "Digit change", "enum", "", "", "", []settingsOption{{"off", "Off"}, {"slide", "Slide"}, {"glitch", "Glitch"}, {"morph", "Morph"}, {"draw", "Draw"}, {"roll", "Roll"}, {"fall", "Fall"}, {"wipe", "Wipe"}, {"blink", "Blink"}}, "How a digit of the time gives way to the new one when the minute or the hour changes."},
			{"display.digit_anim_speed", "Animation speed", "num", "80", "400", "40", nil, "Each step of a digit's change takes this long."},
			{"display.auto_brightness", "Follow the light sensor", "bool", "", "", "", nil, ""},
			{"display.brightness_min", "Dimmest, in a dark room", "num", "1", "16", "1", nil, "1-16: how dim the face goes when the light sensor sees a dark room"},
			{"display.brightness", "Brightness", "num", "1", "16", "1", nil, ""},
			{"display.ha_lost_hint", "No Home Assistant warning", "enum", "", "", "", []settingsOption{{"icon", "Light the warning icon"}, {"icon_blink", "Blink the warning icon"}, {"small", "\"--\" instead of the temperature"}, {"message", "Scroll \"no home assistant\" once a minute"}, {"off", "Show nothing"}}, "What the face shows when Home Assistant is lost"},
			{"display.timer_on_face", "Timer time left on the face", "bool", "", "", "", nil, "While a timer set by voice runs, the small digits count it down in place of the temperature"},
			{"display.timer_tick", "While it counts minutes", "enum", "", "", "", []settingsOption{{"minus", "Ticking minus"}, {"blink", "Blinking"}, {"bar", "Weekday bar"}, {"off", "Nothing"}}, "The sign that a timer's minutes are counting"},
		},
	},
	{
		name: "Weather",
		fields: []settingsField{
			{"weather_entity", "Home Assistant weather entity", "text", "", "", "", nil, "e.g. weather.home (empty = off)"},
		},
	},
	{
		name: "Text messages",
		fields: []settingsField{
			{"display.scroll_ms", "Scroll speed, ms per step", "num", "80", "2000", "10", nil, ""},
		},
	},
	{
		name: "Status LEDs",
		fields: []settingsField{
			{"leds.brightness", "Brightness, %", "num", "0", "100", "5", nil, ""},
			{"leds.animate", "Animate", "bool", "", "", "", nil, "The lights follow what the clock is doing"},
			{"leds.speak_night_light", "Night light follows the voice", "bool", "", "", "", nil, "The night light pulses while the clock speaks"},
		},
	},
	{
		name: "Night schedule",
		fields: []settingsField{
			{"night.enabled", "Night schedule", "bool", "", "", "", nil, "Dim the clock and the lights at night"},
			{"night.schedule", "Night is", "enum", "", "", "", []settingsOption{{"times", "Between fixed times"}, {"sun", "From sunset to sunrise (Home Assistant)"}}, ""},
			{"night.sunset_offset", "Start, minutes after sunset", "num", "-180", "180", "", nil, ""},
			{"night.sunrise_offset", "End, minutes after sunrise", "num", "-180", "180", "", nil, ""},
			{"night.start", "From", "text", "", "", "", nil, "Night from this time; with the sun schedule, the fallback while sunset is not known"},
			{"night.end", "To", "text", "", "", "", nil, "Until this time; with the sun schedule, the fallback for sunrise"},
			{"night.fade_minutes", "Fade in/out over, minutes", "num", "0", "60", "", nil, "Change gradually when the night starts and ends (0: off)"},
			{"night.display", "Clock face at night", "enum", "", "", "", []settingsOption{{"normal", "Unchanged"}, {"dim", "Dimmed"}, {"off", "Off"}, {"off_dark", "Off while the room is dark"}}, ""},
			{"night.display_brightness", "Dimmed brightness", "num", "1", "16", "1", nil, ""},
			{"night.dim_follow", "Follow the room light", "bool", "", "", "", nil, "Dimmer in a darker room; the slider sets the most it gets"},
			{"night.proximity_wake", "Wake on hand experimental", "bool", "", "", "", nil, "Show the clock when a hand comes close"},
			{"night.night_light", "Night light at night", "enum", "", "", "", []settingsOption{{"none", "Leave it alone"}, {"on", "On"}, {"dark", "On while the room is dark"}}, ""},
			{"night.night_light_level", "Night light level", "num", "1", "255", "1", nil, ""},
			{"night.dark_level", "Room is dark below %", "num", "1", "50", "1", nil, "Below this light level (% of the sensor's range) the room counts as dark"},
		},
	},
	{
		name: "Alarms",
		fields: []settingsField{
			{"voice.snooze_minutes", "Snooze", "enum", "", "", "", []settingsOption{{"5", "5 min"}, {"10", "10 min"}, {"15", "15 min"}, {"20", "20 min"}}, ""},
			{"voice.alarm_repeats", "Ring again if not answered", "enum", "", "", "", []settingsOption{{"0", "No, ring once"}, {"1", "Once"}, {"2", "Twice"}, {"3", "Three times"}}, "An alarm nobody stops rings for 5 minutes, then again after the snooze time. Stopping it ends it."},
			{"voice.alarm_speech_every", "Say it every", "enum", "", "", "", []settingsOption{{"30", "30 s"}, {"60", "1 min"}, {"120", "2 min"}, {"300", "5 min"}}, "For every alarm that doesn't choose its own and has no profile, also ones set by voice or Home Assistant. Add one under Your sounds › Wake-up messages."},
		},
	},
	{
		name: "Timers",
		fields: []settingsField{
			{"voice.alarm_sound", "Timer sound", "enum", "", "", "", []settingsOption{{"gentle", "Gentle beeps"}, {"chime", "Chime"}, {"classic", "Classic beeps"}, {"urgent", "Urgent beeps"}, {"morning", "Morning Mood (Grieg)"}, {"birds", "Birdsong"}, {"bells", "Westminster bells"}, {"reveille", "Reveille (bugle)"}, {"rise", "Rising chord"}, {"cuckoo", "Cuckoo"}}, "Gentle is the easiest to stop by voice; the action button always works."},
		},
	},
	{
		name: "Volume",
		fields: []settingsField{
			{"voice.shush", "Shush", "bool", "", "", "", nil, "Shush: while music plays, moving a hand toward the clock turns the volume down and restores it when you move away."},
		},
	},
	{
		name: "Do not disturb",
		fields: []settingsField{
			{"dnd.schedule", "Do not disturb", "enum", "", "", "", []settingsOption{{"none", "Only by hand"}, {"night", "While night mode is on"}, {"times", "Between own times"}}, "Only by hand, while night mode is on, or between own times"},
			{"dnd.start", "From", "text", "", "", "", nil, "Do not disturb from this time"},
			{"dnd.end", "To", "text", "", "", "", nil, "Until this time (the next day if earlier)"},
		},
	},
	{
		name: "Hourly chime",
		fields: []settingsField{
			{"chime.sound", "Chime", "enum", "", "", "", []settingsOption{{"", "Off"}, {"soft", "Soft bell"}, {"twonote", "Two notes"}, {"knock", "Wood knock"}, {"count", "Bell count"}, {"ships", "Ship's bells"}, {"cuckoo", "Cuckoo"}, {"westminster", "Big Ben"}}, ""},
			{"chime.half", "On the half hour too", "bool", "", "", "", nil, "More quietly: one note (Ship's bells always ring then)"},
			{"chime.volume", "Chime volume, %", "num", "10", "100", "10", nil, "A share of the speaker volume, so it stays below music and voice."},
			{"chime.quiet", "Quiet hours", "enum", "", "", "", []settingsOption{{"night", "While night mode is on"}, {"times", "Between own times"}, {"none", "Never quiet"}}, "More quietly while night mode is on or between own times"},
			{"chime.quiet_start", "From", "text", "", "", "", nil, ""},
			{"chime.quiet_end", "To", "text", "", "", "", nil, ""},
			{"chime.not_while_playing", "Not while something plays", "bool", "", "", "", nil, "Skip the chime during music or a sleep sound"},
		},
	},
	{
		name: "Startup sound",
		fields: []settingsField{
			{"voice.startup_sound", "Startup sound", "enum", "", "", "", []settingsOption{{"", "None"}, {"westminster", "Big Ben"}, {"zarathustra", "Also sprach Zarathustra"}, {"morning", "Morning Mood"}, {"reveille", "Reveille"}, {"fifth", "Beethoven's Fifth"}, {"ode", "Ode to Joy"}, {"shipsbell", "Ship's bell"}, {"cuckoo", "Cuckoo"}, {"haircut", "Shave and a haircut"}, {"arpeggio", "Rising chord"}}, "A short tune when the clock starts (p in the list plays one)"},
		},
	},
	{
		name: "DLNA",
		fields: []settingsField{
			{"dlna.server", "Share the USB drive", "bool", "", "", "", nil, "Its music in Home Assistant's media browser and in DLNA apps (VLC, Kodi, BubbleUPnP)"},
			{"dlna.renderer", "Play from DLNA apps", "bool", "", "", "", nil, "Phones, apps and Home Assistant can send music to the clock"},
		},
	},
	{
		name: "Music Assistant",
		fields: []settingsField{
			{"sendspin.enabled", "Sendspin player", "bool", "", "", "", nil, "Music Assistant can play on this clock"},
			{"sendspin.name", "Player name", "text", "", "", "", nil, "empty = the clock's name"},
			{"sendspin.delay_ms", "Extra delay to line up with other speakers, ms", "num", "0", "1000", "10", nil, "When this clock plays ahead of other speakers in a group, delay it by this much"},
			{"sendspin.show_now_playing", "Show now playing", "bool", "", "", "", nil, "Scroll \"artist - title\" when a track starts"},
		},
	},
	{
		name: "FM radio",
		fields: []settingsField{
			{"radio.region", "Region", "enum", "", "", "", []settingsOption{{"europe", "Europe and most of the world"}, {"americas", "The Americas and South Korea"}, {"japan", "Japan"}}, ""},
			{"radio.reception", "Reception", "enum", "", "", "", []settingsOption{{"weak", "Weak: stations far away"}, {"normal", "Normal"}, {"strong", "Strong: a transmitter nearby"}}, "Weak gives the tuner more gain; Strong less, for when stations bleed into each other. Both apply from the next station played, and a new search finds stations with them."},
		},
	},
	{
		name: "Wake word",
		fields: []settingsField{
			{"voice.wake_sensitivity", "Wake word sensitivity", "enum", "", "", "", []settingsOption{{"slight", "Slightly sensitive"}, {"moderate", "Moderately sensitive"}, {"very", "Very sensitive"}}, "Slightly gives the fewest false wakes; very works best with a TV or music on."},
			{"voice.wake_easier_playing", "Easier while the clock plays sound", "bool", "", "", "", nil, "Used while the clock plays sound."},
			{"voice.wake_sound", "Wake sound", "bool", "", "", "", nil, "A chime after the wake word"},
			{"voice.no_speech_beep", "Beep when no speech follows", "bool", "", "", "", nil, "An error beep and a red flash when no command follows the wake word"},
			{"voice.wake_vote", "Nearest clock answers", "bool", "", "", "", nil, "When several clocks hear you, the one that heard you best replies"},
			{"voice.wake_min_level_db", "Ignore quieter than, dBFS", "num", "-80", "0", "1", nil, "Fewer false wakes in a quiet room: a wake word quieter than this at the microphones doesn't count (0: off). The wake word page shows each attempt's level."},
		},
	},
	{
		name: "Stop word",
		fields: []settingsField{
			{"voice.stop_word", "Stop word", "bool", "", "", "", nil, "Say \"stop\" to end a response, media or a ringing timer"},
			{"voice.stop_cutoff", "Stop word threshold", "num", "0.1", "0.9", "0.05", nil, "Lower reacts more easily (default 0.3). A false trigger just stops the sound early."},
		},
	},
	{
		name: "Microphone",
		fields: []settingsField{
			{"voice.mic_gain_db", "Microphone gain, dB", "num", "-12", "24", "1", nil, "Louder or quieter microphone; 0 is the default. Raise it if the wake word is missed from far away"},
			{"voice.mic_null", "Two-mic echo null experimental", "bool", "", "", "", nil, "Cancel the speaker with both microphones while playing"},
		},
	},
	{
		name: "Home Assistant API (optional)",
		fields: []settingsField{
			{"ha_api.url", "Home Assistant URL", "text", "", "", "", nil, "Use the IP address: the clock can't look up .local names."},
			{"ha_api.allow_http", "Allow plain http", "bool", "", "", "", nil, "The token travels unencrypted on your network"},
			{"ha_api.tls_fingerprint", "Pinned certificate (SHA-256)", "text", "", "", "", nil, "Only for an https URL with a self-signed certificate; the web page's Save & test fills it in"},
		},
	},
	{
		name: "Bluetooth proxy",
		fields: []settingsField{
			{"bluetooth.proxy", "Forward nearby Bluetooth to Home Assistant", "bool", "", "", "", nil, "Sends what nearby Bluetooth Low Energy devices broadcast to Home Assistant's Bluetooth integration"},
		},
	},
	{
		name: "Time",
		fields: []settingsField{
			{"time_source", "Time source", "enum", "", "", "", []settingsOption{{"homeassistant", "Home Assistant"}, {"ntp", "NTP server"}, {"both", "Both"}, {"none", "None (leave clock alone)"}}, "Where the clock gets the time; None leaves it alone"},
			{"ntp_server", "NTP server", "text", "", "", "", nil, "Only this server is ever contacted. Empty disables NTP."},
			{"ntp_interval_minutes", "NTP interval, minutes", "num", "1", "", "", nil, "How often the clock asks the NTP server"},
			{"timezone", "Timezone override", "text", "", "", "", nil, "empty = use Home Assistant's (e.g. Europe/Helsinki)"},
		},
	},
	{
		name: "Update",
		fields: []settingsField{
			{"update_check", "Check for updates online", "bool", "", "", "", nil, "Asks GitHub once a day; nothing installs by itself"},
			{"update_ha", "Offer updates in Home Assistant", "bool", "", "", "", nil, "Its Firmware entity shows a new version and can install it"},
		},
	},
}
