package app.clipbridge;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import org.json.JSONObject;

/** A paired phone's dedicated login key. Neither the file grant nor the
 * private overlay key can answer this route-bound challenge. */
final class PeerIdentity implements Wire.PhoneProof {
    private final Wire.Peer target;
    PeerIdentity(Wire.Peer peer) { target=peer; }
    private String alias() throws GeneralSecurityException {
        String scope="ClipBridge.PeerKey.1\n"+target.mode().name()+"\n"+target.pin+"\n"+target.key;
        return "clipbridge-peer-v1-"+Wire.hex(MessageDigest.getInstance("SHA-256").digest(scope.getBytes(StandardCharsets.US_ASCII)));
    }
    static void remove(Wire.Peer peer) {
        if(peer==null)return;
        try {
            KeyStore ks=KeyStore.getInstance("AndroidKeyStore");ks.load(null);
            ks.deleteEntry(new PeerIdentity(peer).alias());
        } catch(Exception ignored){}
    }
    @Override public String sign(String pin,String nonce,JSONObject response) throws Exception {
        if(!target.pin.equals(pin) || !nonce.matches("[a-f0-9]{64}"))throw new GeneralSecurityException();
        String alias=alias();
        KeyStore ks=KeyStore.getInstance("AndroidKeyStore");ks.load(null);
        synchronized(PeerIdentity.class){
            if(!ks.containsAlias(alias)) {
                KeyPairGenerator gen=KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC,"AndroidKeyStore");
                gen.initialize(new KeyGenParameterSpec.Builder(alias,KeyProperties.PURPOSE_SIGN|KeyProperties.PURPOSE_VERIFY)
                    .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1")).setDigests(KeyProperties.DIGEST_SHA256).build());
                gen.generateKeyPair();
            }
        }
        byte[] spki=ks.getCertificate(alias).getPublicKey().getEncoded();
        String own=Wire.hex(MessageDigest.getInstance("SHA-256").digest(spki));
        String input="ClipBridge.PeerSelection.1\n"+pin+"\n"+target.mode().name()+"\n"+nonce+"\n"+own;
        Signature signature=Signature.getInstance("SHA256withECDSA");
        signature.initSign((PrivateKey)ks.getKey(alias,null));
        signature.update(input.getBytes(StandardCharsets.US_ASCII));
        response.put("deviceKey",Base64.getEncoder().encodeToString(spki))
            .put("deviceSignature",Base64.getEncoder().encodeToString(signature.sign()));
        return own;
    }
}
