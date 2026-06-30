export namespace encode {
	
	export class QueueItem {
	    id: string;
	    source_path: string;
	    dest_path: string;
	    disc_type: number;
	    disc_name: string;
	    title_name: string;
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
	    driveCount: number;
	    drives: string[];
	    rawDir: string;
	    encodedDir: string;
	    skipPrompt: boolean;
	    defaultTranscode: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ConfigInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.driveCount = source["driveCount"];
	        this.drives = source["drives"];
	        this.rawDir = source["rawDir"];
	        this.encodedDir = source["encodedDir"];
	        this.skipPrompt = source["skipPrompt"];
	        this.defaultTranscode = source["defaultTranscode"];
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

