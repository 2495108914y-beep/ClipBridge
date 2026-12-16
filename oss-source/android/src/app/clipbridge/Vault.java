package app.clipbridge;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.*;
import android.util.Base64;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.util.*;
import org.json.*;
import javax.crypto.*;
import javax.crypto.spec.GCMParameterSpec;

/** The preference file only contains a random IV and authenticated ciphertext. */
final class Vault {
    private static final String NAME="clipbridge-pair-v1";
    static Wire.Mode mode(Context c) {
        SharedPreferences sp=c.getSharedPreferences(NAME,0);
        try {
            String id=sp.getString("connectionMode",null);
            if(id==null) return sp.getBoolean("relayMode",false)?Wire.Mode.RELAY:Wire.Mode.LAN;
            return Wire.Mode.valueOf(id);
        } catch(IllegalArgumentException | ClassCastException unknown) {
            return null; // Never fall back to another saved profile.
        }
    }
    static boolean setMode(Context c,Wire.Mode mode) {
        return mode!=null && c.getSharedPreferences(NAME,0).edit().putString("connectionMode",mode.name()).commit();
    }
    static String label(Wire.Mode mode) {
        if(mode==Wire.Mode.LAN)return "局域网";
        if(mode==Wire.Mode.RELAY)return "公网中继";
        if(mode==Wire.Mode.VPN)return "组网穿透";
        return "未选择连接方式";
    }
    private static String slot(Wire.Mode mode) {
        return mode==Wire.Mode.RELAY?"sealedRelay":mode==Wire.Mode.VPN?"sealedVpn":"sealed";
    }
    // IV changes on every new enrollment even if the same pairing URI is reused.
    // No URI/key is exported to the file preferences or the desktop.
    static String fileEpoch(Context c) {
        try {
            Wire.Mode selected=mode(c);
            if(selected==null)return "";
            String sealed=c.getSharedPreferences(NAME,0).getString(slot(selected),null);
            if(sealed==null || sealed.isEmpty()) return "";
            return epoch(selected,sealed);
        } catch(Exception invalid) {return "";}
    }
    private static SecretKey secret(boolean create) throws Exception {
        KeyStore ks=KeyStore.getInstance("AndroidKeyStore");
        ks.load(null);
        Key key=ks.getKey(NAME,null);
        if(key instanceof SecretKey) return (SecretKey)key;
        if(!create) throw new KeyStoreException();
        KeyGenerator g=KeyGenerator.getInstance("AES","AndroidKeyStore");
        g.init(new KeyGenParameterSpec.Builder(NAME, KeyProperties.PURPOSE_ENCRYPT|KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return g.generateKey();
    }
    private static String epoch(Wire.Mode mode,String sealed) throws GeneralSecurityException {
        return Wire.hex(MessageDigest.getInstance("SHA-256").digest(
            ("ClipBridge.FileReceive.Profile.1\n"+mode.name()+"\n"+sealed).getBytes(StandardCharsets.UTF_8)));
    }
    static final class Card {
        final String pin,sealed,name;
        final long seen;
        Card(String id,String encoded,String label,long last) {
            pin=id;sealed=encoded;name=Wire.safeName(label,"Windows 电脑");seen=last;
        }
    }
    private static final int MAX=16;
    private static String bookSlot(Wire.Mode mode){return "desktopBook.v1."+mode.name();}
    private static byte[] aad(Wire.Mode mode){return bookSlot(mode).getBytes(StandardCharsets.UTF_8);}
    private static String seal(String text,byte[] associated,boolean create) throws Exception {
        Cipher cipher=Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE,secret(create));
        if(associated!=null)cipher.updateAAD(associated);
        byte[] encrypted=cipher.doFinal(text.getBytes(StandardCharsets.UTF_8));
        return Base64.encodeToString(cipher.getIV(),Base64.NO_WRAP)+":"+Base64.encodeToString(encrypted,Base64.NO_WRAP);
    }
    private static String unseal(String data,byte[] associated) throws Exception {
        if(data==null || data.length()>65536)throw new KeyStoreException();
        String[] parts=data.split(":",-1);
        if(parts.length!=2)throw new KeyStoreException();
        Cipher cipher=Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE,secret(false),new GCMParameterSpec(128,Base64.decode(parts[0],Base64.NO_WRAP)));
        if(associated!=null)cipher.updateAAD(associated);
        return new String(cipher.doFinal(Base64.decode(parts[1],Base64.NO_WRAP)),StandardCharsets.UTF_8);
    }
    private static Wire.Peer decode(String sealed,Wire.Mode mode) throws Exception {
        Wire.Peer p=Wire.Peer.parse(unseal(sealed,null));
        if(p.mode()!=mode)throw new KeyStoreException("Wrong route");
        return p;
    }
    private static LinkedHashMap<String,Card> read(Context c,Wire.Mode mode) throws Exception {
        if(mode==null) throw new KeyStoreException();
        SharedPreferences store=c.getSharedPreferences(NAME,0);
        LinkedHashMap<String,Card> map=new LinkedHashMap<>();
        String book=store.getString(bookSlot(mode),null);
        if(book!=null) {
            JSONArray array=new JSONArray(unseal(book,aad(mode)));
            if(array.length()>MAX)throw new KeyStoreException();
            for(int i=0;i<array.length();i++) {
                JSONObject item=array.getJSONObject(i);
                String pin=item.getString("id"),data=item.getString("value");
                if(!pin.matches("[a-f0-9]{64}") || data.length()>2048 || map.containsKey(pin))throw new KeyStoreException();
                map.put(pin,new Card(pin,data,item.getString("name"),item.getLong("seen")));
            }
        }
        // Keep the exact selected ciphertext in the old 1.8 slot. This
        // imports a single existing peer without re-sealing, losing its
        // KeyStore alias, or silently assigning a peer on removal.
        String active=store.getString(slot(mode),null);
        if(active!=null) {
            Wire.Peer p=decode(active,mode);
            Card old=map.get(p.pin);
            if(old==null || !active.equals(old.sealed))map.put(p.pin,new Card(p.pin,active,"Windows 电脑",0));
        }
        return map;
    }
    private static void commit(Context c,Wire.Mode mode,LinkedHashMap<String,Card> map,Card selected) throws Exception {
        if(mode!=mode(c) || map.size()>MAX || (selected!=null && map.get(selected.pin)!=selected))throw new KeyStoreException();
        JSONArray data=new JSONArray();
        for(Card card:map.values())data.put(new JSONObject().put("id",card.pin).put("value",card.sealed)
            .put("name",card.name).put("seen",card.seen));
        SharedPreferences store=c.getSharedPreferences(NAME,0);
        String old=store.getString(slot(mode),null), prior=store.getString(bookSlot(mode),null);
        String encoded=seal(data.toString(),aad(mode),false);
        if(!store.edit().putString(slot(mode),selected==null?null:selected.sealed)
                .putString(bookSlot(mode),encoded).commit()) {
            // Even a failed commit can change SharedPreferences in memory.
            store.edit().putString(slot(mode),old).putString(bookSlot(mode),prior).commit();
            throw new KeyStoreException("Cannot save peer list");
        }
    }
    static synchronized ArrayList<Card> devices(Context c) throws Exception {
        return new ArrayList<>(read(c,mode(c)).values());
    }
    static synchronized Card entry(Context c,String pin) throws Exception {return read(c,mode(c)).get(pin);}
    static synchronized boolean select(Context c,Wire.Mode mode,String pin) {
        try {
            if(mode!=mode(c))return false;
            LinkedHashMap<String,Card> map=read(c,mode);
            Card choice=map.get(pin);
            if(choice==null || !pin.equals(decode(choice.sealed,mode).pin))return false;
            commit(c,mode,map,choice);
            return true;
        } catch(Exception e){return false;}
    }
    static synchronized void connected(Context c,Wire.Peer peer,String epoch,String name) {
        if(peer==null || peer.mode()!=mode(c) || epoch.isEmpty() || !epoch.equals(fileEpoch(c)))return;
        try {
            LinkedHashMap<String,Card> map=read(c,peer.mode());
            Card old=map.get(peer.pin);
            if(old==null || !old.sealed.equals(c.getSharedPreferences(NAME,0).getString(slot(peer.mode()),null)))return;
            long now=System.currentTimeMillis();
            if(now>=old.seen && now-old.seen<60000 && old.name.equals(name))return;
            Card updated=new Card(old.pin,old.sealed,name,now);
            map.put(old.pin,updated);
            commit(c,peer.mode(),map,updated);
        }catch(Exception ignored){} // Last-seen is cosmetic and never used to authorize.
    }
    static synchronized void save(Context c, Wire.Peer peer) throws Exception {
        Wire.Mode mode=peer.mode();
        if(mode!=mode(c))throw new KeyStoreException("Inactive profile");
        LinkedHashMap<String,Card> map=read(c,mode);
        Card old=map.get(peer.pin);
        Wire.Peer prior=old==null?null:decode(old.sealed,mode);
        if(prior!=null && !peer.pin.equals(prior.pin))throw new KeyStoreException();
        if(prior!=null && prior.uri().equals(peer.uri())) {commit(c,mode,map,old);return;}
        if(old==null && map.size()>=MAX)throw new KeyStoreException("Full");
        String sealed=seal(peer.uri(),null,true);
        Card next=new Card(peer.pin,sealed,old==null?null:old.name,0);
        map.put(next.pin,next);
        commit(c,mode,map,next);
        if(prior!=null) {
            String lost=epoch(mode,old.sealed);
            AutoReceive.clearEpoch(c,mode,lost);
            FileIdentity.remove(lost);
            if(!prior.key.equals(peer.key))PeerIdentity.remove(prior);
        }
    }
    static synchronized Wire.Peer load(Context c) {
        try {
            Wire.Mode mode=mode(c);
            if(mode==null)return null;
            String sealed=c.getSharedPreferences(NAME,0).getString(slot(mode),null);
            return sealed==null?null:decode(sealed,mode);
        } catch(Exception e){return null;}
    }
    static synchronized boolean clear(Context c,String expected) {
        try {
            Wire.Mode mode=mode(c);
            Wire.Peer prior=load(c);
            if(prior==null || !prior.pin.equals(expected))return false;
            LinkedHashMap<String,Card> map=read(c,mode);
            String old=fileEpoch(c);
            map.remove(expected);
            commit(c,mode,map,null);
            AutoReceive.clearEpoch(c,mode,old);
            FileIdentity.remove(old);
            PeerIdentity.remove(prior);
            // A single AES key also protects the inactive saved computers.
            // Never discard that key merely because all selections are empty.
            return true;
        } catch(Exception e) {return false;}
    }
}
