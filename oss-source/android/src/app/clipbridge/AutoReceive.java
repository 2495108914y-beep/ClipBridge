package app.clipbridge;

import android.content.Context;
import android.content.SharedPreferences;
import android.net.Uri;
import android.provider.DocumentsContract;
import java.nio.charset.StandardCharsets;
import java.util.UUID;
import javax.net.ssl.SSLSocket;

/**
 * Non-transferable file permission. Separate for each confirmed profile,
 * desktop certificate, enrollment and exact local folder. Missing or broken
 * authorizations always degrade to the normal per-offer picker.
 */
final class AutoReceive {
    private AutoReceive() {}
    private static final String PREFIX="autoReceiveFiles.v1.";
    private static String key(Context c,Wire.Mode mode) {return PREFIX+mode.name()+"."+Vault.fileEpoch(c);}
    static void clearEpoch(Context c,Wire.Mode mode,String epoch) {
        if(!epoch.isEmpty())Preferences.store(c).edit().remove(PREFIX+mode.name()+"."+epoch).commit();
    }
    private static boolean suspended;
    static boolean local(Uri tree) {
        try {
            if(tree==null || !"content".equals(tree.getScheme()) || !DocumentsContract.isTreeUri(tree)) return false;
            String doc=DocumentsContract.getTreeDocumentId(tree);
            if("com.android.providers.downloads.documents".equals(tree.getAuthority())) return true;
            if(!"com.android.externalstorage.documents".equals(tree.getAuthority())) return false;
            // Automatic mode needs a capacity check covering both cache and destination.
            // Unknown providers (including cloud folders) retain the manual picker.
            return doc.startsWith("primary:") || doc.startsWith("home:");
        } catch(RuntimeException e) {return false;}
    }
    private static String scope(Context c,Wire.Peer peer,Uri tree) {
        if(peer==null || !local(tree) || peer.mode()!=Vault.mode(c)) return "";
        String epoch=Vault.fileEpoch(c);
        if(epoch.isEmpty())return "";
        String value="ClipBridge.FileReceive.Grant.1\n"+epoch+"\n"+peer.pin+"\n"+tree;
        return Wire.hex(FileWire.digest().digest(value.getBytes(StandardCharsets.UTF_8)));
    }
    static synchronized boolean set(Context c,Wire.Peer peer,boolean on) {
        Wire.Mode mode=Vault.mode(c);
        if(mode==null) return false;
        try {
            SharedPreferences.Editor edit=Preferences.store(c).edit();
            if(on) {
                String tag=scope(c,peer,FolderSaver.selected(c));
                if(tag.isEmpty()) return false;
                edit.putString(key(c,mode),tag+":"+UUID.randomUUID().toString());
            } else edit.remove(key(c,mode));
            if(!edit.commit()) {
                // A failed SharedPreferences commit may still update process memory.
                suspended=true;
                Preferences.store(c).edit().remove(key(c,mode)).commit();
                return false;
            }
            suspended=false;
            return true;
        } catch(RuntimeException invalid) {suspended=true;return false;}
    }
    static void clearWith(Context c,SharedPreferences.Editor editor) {
        for(String k:Preferences.store(c).getAll().keySet()) if(k.startsWith(PREFIX))editor.remove(k);
    }
    private static synchronized String active(Context c,Wire.Peer peer,Uri tree) {
        if(suspended) return "";
        try {
            String tag=scope(c,peer,tree);
            if(tag.isEmpty()) return "";
            String saved=Preferences.store(c).getString(key(c,peer.mode()),"");
            return saved!=null && saved.length()==101 && saved.startsWith(tag+":")?saved:"";
        } catch(RuntimeException e) {return "";}
    }
    static boolean enabled(Context c,Wire.Peer peer,Uri tree) {return !active(c,peer,tree).isEmpty();}
    static final class Grant {
        final Uri tree;
        final String token;
        Grant(Uri t,String g) {tree=t;token=g;}
        boolean valid(SyncService service,SSLSocket socket) {
            try {
                return tree.equals(FolderSaver.selected(service)) &&
                    token.equals(active(service,service.filePeer(socket),tree));
            } catch(RuntimeException e) {return false;}
        }
    }
    static Grant offer(SyncService service,SSLSocket socket) {
        try {
            Wire.Peer peer=service.filePeer(socket);
            if(peer==null)return null;
            Uri tree=FolderSaver.selected(service);
            String grant=active(service,peer,tree);
            return grant.isEmpty()?null:new Grant(tree,grant);
        } catch(RuntimeException invalid) {return null;}
    }
}
