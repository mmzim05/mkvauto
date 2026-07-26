export namespace config {
	
	export class AllSettings {
	    rawDir: string;
	    encodedDir: string;
	    drives: string[];
	    hbBinary: string;
	    hbPresetsDir: string;
	    hbThreads: number;
	    blurayAudio: string[];
	    bluraySubtitle: string[];
	    dvdAudio: string[];
	    dvdSubtitle: string[];
	    uhd4kAudio: string[];
	    uhd4kSubtitle: string[];
	    mkvBinary: string;
	    movieMinMins: number;
	    episodeMinMins: number;
	    sizeTolerance: number;
	    skipBluray: boolean;
	    skipDVD: boolean;
	    skipUHD4K: boolean;
	    skipPrompt: boolean;
	    defaultTranscode: boolean;
	    discordWebhook: string;
	    ntfyURL: string;
	    tmdbEnabled: boolean;
	    tmdbAPIKey: string;
	
	    static createFrom(source: any = {}) {
	        return new AllSettings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.rawDir = source["rawDir"];
	        this.encodedDir = source["encodedDir"];
	        this.drives = source["drives"];
	        this.hbBinary = source["hbBinary"];
	        this.hbPresetsDir = source["hbPresetsDir"];
	        this.hbThreads = source["hbThreads"];
	        this.blurayAudio = source["blurayAudio"];
	        this.bluraySubtitle = source["bluraySubtitle"];
	        this.dvdAudio = source["dvdAudio"];
	        this.dvdSubtitle = source["dvdSubtitle"];
	        this.uhd4kAudio = source["uhd4kAudio"];
	        this.uhd4kSubtitle = source["uhd4kSubtitle"];
	        this.mkvBinary = source["mkvBinary"];
	        this.movieMinMins = source["movieMinMins"];
	        this.episodeMinMins = source["episodeMinMins"];
	        this.sizeTolerance = source["sizeTolerance"];
	        this.skipBluray = source["skipBluray"];
	        this.skipDVD = source["skipDVD"];
	        this.skipUHD4K = source["skipUHD4K"];
	        this.skipPrompt = source["skipPrompt"];
	        this.defaultTranscode = source["defaultTranscode"];
	        this.discordWebhook = source["discordWebhook"];
	        this.ntfyURL = source["ntfyURL"];
	        this.tmdbEnabled = source["tmdbEnabled"];
	        this.tmdbAPIKey = source["tmdbAPIKey"];
	    }
	}

}

export namespace encode {
	
	export class QueueItem {
	    id: string;
	    source_path: string;
	    dest_path: string;
	    disc_type: number;
	    disc_name: string;
	    title_name: string;
	    preset_file?: string;
	    preset_label?: string;
	    status: number;
	    progress: number;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    started_at?: any;
	    // Go type: time
	    completed_at?: any;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new QueueItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.source_path = source["source_path"];
	        this.dest_path = source["dest_path"];
	        this.disc_type = source["disc_type"];
	        this.disc_name = source["disc_name"];
	        this.title_name = source["title_name"];
	        this.preset_file = source["preset_file"];
	        this.preset_label = source["preset_label"];
	        this.status = source["status"];
	        this.progress = source["progress"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.started_at = this.convertValues(source["started_at"], null);
	        this.completed_at = this.convertValues(source["completed_at"], null);
	        this.error = source["error"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace ui {
	
	export class ConfigInfo {
	    rawDir: string;
	    encodedDir: string;
	    drives: string[];
	    driveCount: number;
	    hbBinary: string;
	    hbPresetsDir: string;
	    hbThreads: number;
	    blurayAudio: string;
	    bluraySubtitle: string;
	    dvdAudio: string;
	    dvdSubtitle: string;
	    uhd4kAudio: string;
	    uhd4kSubtitle: string;
	    blurayPreset: string;
	    dvdPreset: string;
	    uhd4kPreset: string;
	    mkvBinary: string;
	    movieMinMins: number;
	    episodeMinMins: number;
	    sizeTolerance: number;
	    skipBluray: boolean;
	    skipDVD: boolean;
	    skipUHD4K: boolean;
	    skipPrompt: boolean;
	    defaultTranscode: boolean;
	    discordWebhook: string;
	    ntfyURL: string;
	    tmdbEnabled: boolean;
	    tmdbAPIKey: string;
	
	    static createFrom(source: any = {}) {
	        return new ConfigInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.rawDir = source["rawDir"];
	        this.encodedDir = source["encodedDir"];
	        this.drives = source["drives"];
	        this.driveCount = source["driveCount"];
	        this.hbBinary = source["hbBinary"];
	        this.hbPresetsDir = source["hbPresetsDir"];
	        this.hbThreads = source["hbThreads"];
	        this.blurayAudio = source["blurayAudio"];
	        this.bluraySubtitle = source["bluraySubtitle"];
	        this.dvdAudio = source["dvdAudio"];
	        this.dvdSubtitle = source["dvdSubtitle"];
	        this.uhd4kAudio = source["uhd4kAudio"];
	        this.uhd4kSubtitle = source["uhd4kSubtitle"];
	        this.blurayPreset = source["blurayPreset"];
	        this.dvdPreset = source["dvdPreset"];
	        this.uhd4kPreset = source["uhd4kPreset"];
	        this.mkvBinary = source["mkvBinary"];
	        this.movieMinMins = source["movieMinMins"];
	        this.episodeMinMins = source["episodeMinMins"];
	        this.sizeTolerance = source["sizeTolerance"];
	        this.skipBluray = source["skipBluray"];
	        this.skipDVD = source["skipDVD"];
	        this.skipUHD4K = source["skipUHD4K"];
	        this.skipPrompt = source["skipPrompt"];
	        this.defaultTranscode = source["defaultTranscode"];
	        this.discordWebhook = source["discordWebhook"];
	        this.ntfyURL = source["ntfyURL"];
	        this.tmdbEnabled = source["tmdbEnabled"];
	        this.tmdbAPIKey = source["tmdbAPIKey"];
	    }
	}
	export class PresetEntry {
	    name: string;
	    file: string;
	    isBuiltin: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PresetEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.file = source["file"];
	        this.isBuiltin = source["isBuiltin"];
	    }
	}
	export class PresetData {
	    custom: PresetEntry[];
	    builtin: PresetEntry[];
	
	    static createFrom(source: any = {}) {
	        return new PresetData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.custom = this.convertValues(source["custom"], PresetEntry);
	        this.builtin = this.convertValues(source["builtin"], PresetEntry);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

