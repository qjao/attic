package main

import "testing"

// The shapes of these names are real, the games are not.
func TestParseName(t *testing.T) {
	for _, c := range []struct{ raw, title, version, platform string }{
		{"2_anchor_2_brick_basket", "2 Anchor 2 Brick Basket", "", ""},
		{"007 First Candy [Some Repack]", "007 First Candy", "", ""},
		{"30XX.Copper.Lamp-GROUPA", "30XX Copper Lamp", "", ""},
		{"100.Delta.Frog.build.74964372", "100 Delta Frog", "build 74964372", ""},
		{"101 Frog Dragon in Balloon v1.0 (Build 72721990)", "101 Frog Dragon in Balloon", "1.0", ""},
		{"A Engine to the Barn [Some Repack]", "A Engine to the Barn", "", ""},
		{"A.Cabinet's.Adventure.v1.2.1.x64.Linux", "A Cabinet's Adventure", "1.2.1", "linux"},
		{"A.Cork.Dune.of.Frog.Incl.Diamond.Fern.DLC.v2025.08.08.Windows", "A Cork Dune of Frog", "2025.08.08", "windows"},
		{"A.Ember.Gate.v1.11.17.BuildID.27504226.Linux", "A Ember Gate", "1.11.17", "linux"},
		{"A.Ember.Gate.v1.11.17.BuildID.70765091.Windows", "A Ember Gate", "1.11.17", "windows"},
		{"A.Blueberry.Dune.of.Frog-GROUPA", "A Blueberry Dune of Frog", "", ""},
		{"Flute the Hill", "Flute the Hill", "", ""},
		{"airplane_grape_5f6049d_81800", "Airplane Grape", "", ""},
		{"Fog.Backpack.Crocodile.Dragonfly.B28134506.MULTi7.REPACK-GrOu", "Fog Backpack Crocodile Dragonfly", "build 28134506", ""},
		{"HAZEL_v1.3.8", "HAZEL", "1.3.8", ""},
		{"Inlet 64", "Inlet 64", "", ""},
		{"Carousel.Forest-GRUP", "Carousel Forest", "", ""},
		{"Carousel.Emerald_v1.10_(64bit)_(82299)-GOG", "Carousel Emerald", "1.10", ""},
		{"feather_owl_1.1-1_(64bit)_(86371)", "Feather Owl", "1.1-1", ""},
		{"Jam.Update.v20230317-GROUPA", "Jam", "20230317", ""},
		{"Jam-GROUPA", "Jam", "", ""},
		{"gondola_60795", "Gondola", "", ""},
		{"Log.Jelly.v1.0.20251008.01", "Log Jelly", "1.0.20251008.01", ""},
		{"MAP.IRIS.JADE.Update.v1.5.3-GRUP", "MAP IRIS JADE", "1.5.3", ""},
		{"Knoll v0.3.1.5", "Knoll", "0.3.1.5", ""},
		{"Dinosaur.Harvest.v1.0.1.2.REPACK-GrOu", "Dinosaur Harvest", "1.0.1.2", ""},
		{"Garden.Kite.v2024-10-31.BuildID.28791926.Windows", "Garden Kite", "2024-10-31", "windows"},
		{"Leaf 1800 [Some Repack]", "Leaf 1800", "", ""},
		{"Elephant-GROUPSiDEB", "Elephant", "", ""},
		{"harbor.island.evergreen.game-(37950)", "Harbor Island Evergreen Game", "", ""},
		{"IcebergFirewoodJacket", "Iceberg Firewood Jacket", "", ""},
		{"goldfish_journey_kettle_windows_gog_(15332)", "Goldfish Journey Kettle", "", "windows"},
		{"Hedgehog - A Mint-Icebreak Fireplace [Some Repack]", "Hedgehog - A Mint-Icebreak Fireplace", "", ""},
		{"ladder_lemon_-_nest_a_maple_0.0.11_(64bit)_(36208)", "Ladder Lemon - Nest a Maple", "0.0.11", ""},
		{"Kingdom_6.2-win", "Kingdom", "6.2", "windows"},
		{"Gardeners.North.Marble.v1.1.1.REPACK-GrOu", "Gardeners North Marble", "1.1.1", ""},
		{"Lantern.Olive.NUT.v0.3.3-GRUP3", "Lantern Olive NUT", "0.3.3", ""},
		{"Pearl 50 [Some Repack]", "Pearl 50", "", ""},
		{"Meadows.Oven.2.Pond.Notepad.And.the.Needle.Quilt.DX-GROUPA", "Meadows Oven 2 Pond Notepad And the Needle Quilt DX", "", ""},
		{"Hazelnuts.v2021.Incl.DLC.Linux.S-groupc", "Hazelnuts", "2021", "linux"},
		// Names that the first version got wrong.
		{"river_quay_of_reed_release_1_1_2_fixed_dll_37066", "River Quay of Reed", "1.1.2", ""},
		{"salt_jellybay_we_re_in_stone_1_1_4_2_71174", "Salt Jellybay We're in Stone", "1.1.4.2", ""},
		{"orange_to_pepper_quartz_1_5_linux_80923", "Orange to Pepper Quartz", "1.5", "linux"},
		{"octopus_1_0_9_2_381e5428_31042", "Octopus", "1.0.9.2", ""},
		{"jellyfish_41471c_linux_80472", "Jellyfish", "41471c", "linux"},
		{"penguin_rainbow_73650_win_(64bit)_(54454)", "Penguin Rainbow", "73650", "windows"},
		{"setup_keyboard_tide_7_(39948)", "Keyboard Tide", "7", ""},
		{"setup_a_ribbon_dune_of_frog_2.0egog_(64bit)_(52110)", "A Ribbon Dune of Frog", "2.0e", ""},
		{"setup_tulip_tulip-1.5.0-gog-fixed_(35511)", "Tulip", "1.5.0", ""},
		{"setup_pie_umber_ii_1.7.7.4_(61815)", "Pie Umber II", "1.7.7.4", ""},
		{"lighthoustm_2_1.5.13160_final_technical_update_hotfix_1_(64bit)_(59068)", "Lighthous 2", "1.5.13160", ""},
		{"gog_violet_candy_seagull_2.8.0.9", "Violet Candy Seagull", "2.8.0.9", ""},
		{"game-ribbon.of.vase-(83608)", "Ribbon of Vase", "", ""},
		{"PCGAME-Wren.Wheat.Build.28867874-GRD", "Wren Wheat", "build 28867874", ""},
		{"LavenderLinux_230529_2920532484", "Lavender", "", "linux"},
		{"Saddle_Acorn-Group1234", "Saddle Acorn", "", ""},
		{"Moonlight2 b71900844", "Moonlight 2", "build 71900844", ""},
		{"Q3LT - Update 119", "Q3LT", "119", ""},
		{"Mountain Rug 2025-10-07", "Mountain Rug", "2025-10-07", ""},
		{"Thunder Birch Cedar (build 25.11.2022)", "Thunder Birch Cedar", "25.11.2022", ""},
		{"Nightfall.Build.v1.0.12.(64bit).(31599).Windows-GOG", "Nightfall Build", "1.0.12", "windows"},
		{"Teapot [v0.201a] [Steam] [Build 78515549] [2026-11-28] [Windows] [Public]", "Teapot", "0.201a", "windows"},
		{"101 Frog Dragon in Yarn v1.0 (Build16830874)", "101 Frog Dragon in Yarn", "1.0", ""},
		{"Frog Dragon Walnut the Daisy 2 v2025-06-12", "Frog Dragon Walnut the Daisy 2", "2025-06-12", ""},
		{"The Umbrella Bell - A Sun Notebook (70574) [GOG]", "The Umbrella Bell - A Sun Notebook", "", ""},
		{"ES-DE", "ES-DE", "", ""},
		// Names that must not be over-cleaned.
		{"Half-Life 2", "Half-Life 2", "", ""},
		{"Half-Life", "Half-Life", "", ""},
		{"Cyberpunk 2077", "Cyberpunk 2077", "", ""},
		{"setup_village_1.4.0.0_(64bit)_(90182)", "Village", "1.4.0.0", ""},
		{"a-ember-gate-linux", "A Ember Gate", "", "linux"},
		{"Eagle.II.Early.Access.v0.9-TAG", "Eagle II", "0.9", ""},
		{"Bell Fjord + 5 DLCs", "Bell Fjord", "", ""},
		{"Install.Me.v2", "Install Me", "2", ""},
		{"Pineapple", "Pineapple", "", ""},
	} {
		n := parseName(c.raw)
		if n.Title != c.title || n.Version != c.version || n.Platform != c.platform {
			t.Errorf("%s\n got %q %q %q\nwant %q %q %q", c.raw, n.Title, n.Version, n.Platform, c.title, c.version, c.platform)
		}
	}
	for raw, update := range map[string]bool{
		"Jam-GROUPA": false, "Jam.Update.v20230317-GROUPA": true, "My.Yellow.Tin.Patch.v71027002-GROUPEF": true,
		"Raspberry.Zipper.2.v1.0-v1.0x.Plus.39.Trainer-GRiUP": true, "CLAY.DRUM.Echo.Orchards.DLC.Pack-GRUP": true,
		"Q3LT - Update 119": false, "setup_whisper_2.0_hotfix_(26376)": false, "Ghost Urn v1.71208 + DLC": false,
	} {
		if parseName(raw).Update != update {
			t.Errorf("%s: update should be %v", raw, update)
		}
	}
	for _, v := range [][2]string{{"1.9", "1.10"}, {"1.092", "1.11"}, {"2025.08.08", "2025.10.01"}, {"1.2.06.01", "1.2.06.03"}} {
		if !versionLess(v[0], v[1]) || versionLess(v[1], v[0]) {
			t.Error("versionLess", v)
		}
	}
	if titleKey("Gardener's Oath") != titleKey("Gardeners.Oath") {
		t.Error("titleKey")
	}
}
