package moe.matsuri.nb4a.proxy.whynet;

import androidx.annotation.NonNull;

import com.esotericsoftware.kryo.io.ByteBufferInput;
import com.esotericsoftware.kryo.io.ByteBufferOutput;

import org.jetbrains.annotations.NotNull;

import io.nekohasekai.sagernet.fmt.AbstractBean;
import io.nekohasekai.sagernet.fmt.KryoConverters;

public class WhyNetBean extends AbstractBean {

    public static final Creator<WhyNetBean> CREATOR = new CREATOR<WhyNetBean>() {
        @NonNull
        @Override
        public WhyNetBean newInstance() {
            return new WhyNetBean();
        }

        @Override
        public WhyNetBean[] newArray(int size) {
            return new WhyNetBean[size];
        }
    };

    public String token;
    public String mode;
    public String sni;
    public String pinSHA256;
    public Boolean allowInsecure;
    public Integer upMbps;
    public Integer downMbps;
    public Integer udpPort;
    public Boolean isYNet2;

    @Override
    public void initializeDefaultValues() {
        super.initializeDefaultValues();
        if (token == null) token = "";
        if (mode == null || mode.isEmpty()) mode = "hybrid";
        if (sni == null) sni = "";
        if (pinSHA256 == null) pinSHA256 = "";
        if (allowInsecure == null) allowInsecure = true;
        if (upMbps == null) upMbps = 0;
        if (downMbps == null) downMbps = 0;
        if (udpPort == null) udpPort = 0;
        if (isYNet2 == null) isYNet2 = false;
    }

    @Override
    public void serialize(ByteBufferOutput output) {
        output.writeInt(2);
        super.serialize(output);
        output.writeString(token);
        output.writeString(mode);
        output.writeString(sni);
        output.writeString(pinSHA256);
        output.writeBoolean(allowInsecure);
        output.writeInt(upMbps);
        output.writeInt(downMbps);
        output.writeInt(udpPort);
        output.writeBoolean(isYNet2 != null && isYNet2);
    }

    @Override
    public void deserialize(ByteBufferInput input) {
        int version = input.readInt();
        super.deserialize(input);
        token = input.readString();
        mode = input.readString();
        sni = input.readString();
        pinSHA256 = input.readString();
        allowInsecure = input.readBoolean();
        upMbps = input.readInt();
        downMbps = input.readInt();
        if (version >= 1) {
            udpPort = input.readInt();
        }
        if (version >= 2) {
            isYNet2 = input.readBoolean();
        } else {
            isYNet2 = false;
        }
    }

    @NotNull
    @Override
    public WhyNetBean clone() {
        return KryoConverters.deserialize(new WhyNetBean(), KryoConverters.serialize(this));
    }
}
