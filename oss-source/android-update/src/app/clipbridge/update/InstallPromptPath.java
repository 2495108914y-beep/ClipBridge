package app.clipbridge.update;

import java.util.regex.Pattern;

/** Platform staging path for this exact ordinary, non-incremental session. */
final class InstallPromptPath {
    static final String CONFIRM_INSTALL="android.content.pm.action.CONFIRM_INSTALL";
    private static final String CONFIRM_PERMISSIONS="android.content.pm.action.CONFIRM_PERMISSIONS";
    private static final Pattern ADOPTED=Pattern.compile(
        "/mnt/expand/[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}/app/");
    private InstallPromptPath(){}
    static boolean allowedAction(String action,int sdk) {
        return CONFIRM_INSTALL.equals(action) || (sdk>=26 && sdk<=28 && CONFIRM_PERMISSIONS.equals(action));
    }
    static boolean allowed(String path,int sessionId) {
        if(path==null || path.length()>160 || sessionId<=0) return false;
        String suffix="vmdl"+sessionId+".tmp/base.apk";
        if(!path.endsWith(suffix)) return false;
        String prefix=path.substring(0,path.length()-suffix.length());
        return "/data/app/".equals(prefix)||ADOPTED.matcher(prefix).matches();
    }
}
